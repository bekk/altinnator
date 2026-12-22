package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	altinnatorv1alpha1 "github.com/kartverket/altinnator/api/v1alpha1"
	"github.com/kartverket/altinnator/internal/mps"
	"github.com/kartverket/altinnator/pkg/altinn"
	"github.com/kartverket/altinnator/pkg/log"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

const (
	readyCondition = "Ready"
	driftCondition = "DriftCorrected"
)

// Ready reasons for a resource Altinn will never take as it is
const (
	reasonRejected  = "Rejected"
	reasonTaken     = "Taken"
	reasonWithdrawn = "Withdrawn"
)

// Ready reason for a withdrawal Altinn will never take until the spec changes
const reasonWithdrawRejected = "WithdrawRejected"

const withdrawFinalizer = "altinnator.kartverket.no/withdraw"

// Changes made directly in Altinn cause no event in the cluster. Each resource is looked at again
// every requeueInterval, and Altinn is read again once the last sync is older than staleSyncThreshold.
const (
	requeueInterval    = 8 * time.Hour
	staleSyncThreshold = 7 * 24 * time.Hour
)

// Lets a team have Altinn read again before the last sync is stale
const resyncAnnotation = "altinnator.kartverket.no/resync"

// MaskinportenSchemaResourceReconciler reconciles a MaskinportenSchemaResource object
type MaskinportenSchemaResourceReconciler struct {
	client.Client
	Altinn   *mps.Service
	Recorder events.EventRecorder
}

// SetupWithManager sets up the controller with the Manager.
func (r *MaskinportenSchemaResourceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Recorder == nil {
		r.Recorder = mgr.GetEventRecorder("altinnator")
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(
			&altinnatorv1alpha1.MaskinportenSchemaResource{},
			builder.WithPredicates(predicate.Or(
				predicate.GenerationChangedPredicate{},
				predicate.AnnotationChangedPredicate{},
			)),
		).
		Complete(r)
}

// +kubebuilder:rbac:groups=altinnator.kartverket.no,resources=maskinportenschemaresources,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=altinnator.kartverket.no,resources=maskinportenschemaresources/finalizers,verbs=update
// +kubebuilder:rbac:groups=altinnator.kartverket.no,resources=maskinportenschemaresources/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconcile makes the resource in Altinn match the MaskinportenSchemaResource, and shows how that went in its Ready
// condition.
func (r *MaskinportenSchemaResourceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	resource := new(altinnatorv1alpha1.MaskinportenSchemaResource)
	if err := r.Get(ctx, req.NamespacedName, resource); err != nil {
		if apierrors.IsNotFound(err) {
			rLog := log.GetLogger(ctx)
			rLog.Debug("MaskinportenSchemaResource is gone, so there is nothing to do")
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("failed to get MaskinportenSchemaResource: %w", err)
	}
	ctx = ctrl.LoggerInto(ctx, ctrl.LoggerFrom(ctx).WithValues(
		"resourceId", resource.Spec.ResourceID, "generation", resource.Generation,
	))
	rLog := log.GetLogger(ctx)

	switch action := decide(resource, time.Now()); action {
	case actionSkipUpToDate:
		rLog.Debug("Skipping, since the resource in Altinn matched the spec at the last sync",
			"lastSync", resource.Status.SynchronizationTime.Time, "requeueAfter", requeueInterval.String())
		return ctrl.Result{RequeueAfter: requeueInterval}, nil
	case actionSkipRefused:
		rLog.Debug("Skipping, since Altinn refused the resource as it is. Change the spec or add the resync "+
			"annotation to try again", "reason", readyReason(resource))
		return ctrl.Result{}, nil
	case actionWithdraw:
		return ctrl.Result{}, r.withdraw(ctx, resource)
	case actionSkipWithdrawRejected:
		rLog.Debug("Not withdrawing again, since Altinn rejected the withdrawal and the spec has not changed")
		return ctrl.Result{}, nil
	case actionLetGo:
		rLog.Debug("The deletionPolicy is no longer Withdraw, so the resource is left in Altinn")
		return ctrl.Result{}, r.letGo(ctx, resource)
	case actionLeave:
		rLog.Debug("Being deleted without the withdraw finalizer, so the resource is left in Altinn")
		return ctrl.Result{}, nil
	case actionSync:
		return r.sync(ctx, resource)
	default:
		return ctrl.Result{}, fmt.Errorf("unknown action %q", action)
	}
}

// sync makes the resource in Altinn match the spec, and shows in the status how that went
func (r *MaskinportenSchemaResourceReconciler) sync(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
) (ctrl.Result, error) {
	rLog := log.GetLogger(ctx)
	if err := r.setFinalizer(ctx, resource); err != nil {
		return ctrl.Result{}, err
	}

	syncCtx := ctrl.LoggerInto(ctx, ctrl.LoggerFrom(ctx).WithValues("wasInSync", inSync(resource)))
	result, syncErr := r.Altinn.Sync(syncCtx, resource.Spec.ResourceID, contentFrom(resource.Spec))
	recorded := recordSync(resource, result, syncErr, time.Now())
	if recorded.drift != "" {
		r.Recorder.Eventf(resource, nil, corev1.EventTypeWarning, reasonChangedInAltinn, "Overwrite", "%s", recorded.drift)
	}
	var err error
	if recorded.retry {
		err = syncErr
	}
	if recorded.changed {
		err = errors.Join(err, r.Status().Update(ctx, resource))
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	// Left in place, the annotation could not be set again to have the resource looked at again
	if err := r.removeResyncAnnotation(ctx, resource); err != nil {
		return ctrl.Result{}, err
	}
	// Altinn will never take the resource as it is, and the status says why
	if syncErr != nil {
		rLog.Info("Altinn refused the resource as it is, so it is not tried again. Change the spec or add the "+
			"resync annotation to try again", "reason", readyReason(resource), "error", syncErr.Error())
		return ctrl.Result{}, nil
	}
	return ctrl.Result{RequeueAfter: requeueInterval}, nil
}

// readyReason is the reason of the Ready condition, or "" when there is none
func readyReason(resource *altinnatorv1alpha1.MaskinportenSchemaResource) string {
	if ready := meta.FindStatusCondition(resource.Status.Conditions, readyCondition); ready != nil {
		return ready.Reason
	}
	return ""
}

func (r *MaskinportenSchemaResourceReconciler) removeResyncAnnotation(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
) error {
	if !resyncRequested(resource) {
		return nil
	}
	// Without the lock, removing the only annotation sends annotations: null, which would also remove any added
	// since the resource was read
	patch := client.MergeFromWithOptions(resource.DeepCopy(), client.MergeFromWithOptimisticLock{})
	delete(resource.Annotations, resyncAnnotation)
	if err := r.Patch(ctx, resource, patch); err != nil {
		return fmt.Errorf("failed to remove the %s annotation: %w", resyncAnnotation, err)
	}
	rLog := log.GetLogger(ctx)
	rLog.Debug("Removed the resync annotation")
	return nil
}

// setFinalizer makes sure the finalizer is there exactly when deleting the MaskinportenSchemaResource is to withdraw
// the resource in Altinn, so that it is in place before anything is written to Altinn.
func (r *MaskinportenSchemaResourceReconciler) setFinalizer(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
) error {
	if resource.Spec.DeletionPolicy == altinnatorv1alpha1.DeletionPolicyWithdraw {
		if !controllerutil.AddFinalizer(resource, withdrawFinalizer) {
			return nil
		}
	} else if !controllerutil.RemoveFinalizer(resource, withdrawFinalizer) {
		return nil
	}
	if err := r.Update(ctx, resource); err != nil {
		return fmt.Errorf("failed to set finalizer: %w", err)
	}
	rLog := log.GetLogger(ctx)
	if resource.Spec.DeletionPolicy == altinnatorv1alpha1.DeletionPolicyWithdraw {
		rLog.Debug("Added the withdraw finalizer, since the deletionPolicy is Withdraw")
	} else {
		rLog.Debug("Removed the withdraw finalizer, since the deletionPolicy is Retain")
	}
	return nil
}

// withdraw withdraws the resource in Altinn, since Altinn does not allow deleting it, and then lets the
// MaskinportenSchemaResource go. It keeps the finalizer when withdrawing fails, and returns an error only when trying
// again may help.
func (r *MaskinportenSchemaResourceReconciler) withdraw(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
) error {
	_, err := r.Altinn.Withdraw(ctx, resource.Spec.ResourceID)
	if err == nil {
		return r.letGo(ctx, resource)
	}

	err = fmt.Errorf("failed to withdraw resource %s in Altinn: %w", resource.Spec.ResourceID, err)
	rejected := errors.Is(err, altinn.ErrRejected)
	reason := "WithdrawFailed"
	if rejected {
		reason = reasonWithdrawRejected
	}
	meta.SetStatusCondition(&resource.Status.Conditions, metav1.Condition{
		Type:               readyCondition,
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		Message:            err.Error(),
		ObservedGeneration: resource.Generation,
	})
	updateErr := r.Status().Update(ctx, resource)
	if !rejected {
		return errors.Join(err, updateErr)
	}
	// Altinn rejects the same withdrawal every time. A new spec, such as deletionPolicy Retain, tries again.
	if updateErr == nil {
		rLog := log.GetLogger(ctx)
		rLog.Info("Altinn rejected the withdrawal, so it is not tried again. Change the spec to try again, "+
			"or set deletionPolicy Retain to let the MaskinportenSchemaResource go", "error", err.Error())
	}
	return updateErr
}

// letGo removes the finalizer, so that the MaskinportenSchemaResource can be deleted
func (r *MaskinportenSchemaResourceReconciler) letGo(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
) error {
	controllerutil.RemoveFinalizer(resource, withdrawFinalizer)
	if err := r.Update(ctx, resource); err != nil {
		return fmt.Errorf("failed to remove finalizer: %w", err)
	}
	rLog := log.GetLogger(ctx)
	rLog.Debug("Removed the withdraw finalizer, so the MaskinportenSchemaResource can go")
	return nil
}

func contentFrom(spec altinnatorv1alpha1.MaskinportenSchemaResourceSpec) altinn.MaskinportenSchemaContent {
	content := altinn.MaskinportenSchemaContent{
		Scopes:                spec.Scopes,
		Title:                 altinn.MultilingualText(spec.Title),
		Description:           altinn.MultilingualText(spec.Description),
		DelegationDescription: altinn.MultilingualText(spec.DelegationDescription),
		Homepage:              string(spec.Homepage),
	}
	for _, point := range spec.ContactPoints {
		content.ContactPoints = append(content.ContactPoints, altinn.ContactPoint{
			Category:    point.Category,
			Email:       string(point.Email),
			Telephone:   string(point.Telephone),
			ContactPage: string(point.ContactPage),
		})
	}
	for _, keyword := range spec.Keywords {
		content.Keywords = append(content.Keywords, altinn.Keyword(keyword))
	}
	return content
}
