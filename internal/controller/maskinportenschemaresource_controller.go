package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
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

	if !resource.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.withdraw(ctx, resource)
	}
	if upToDate(resource) {
		rLog.Debug("Skipping, since the resource in Altinn matched the spec at the last sync",
			"lastSync", resource.Status.SynchronizationTime.Time, "requeueAfter", requeueInterval.String())
		return ctrl.Result{RequeueAfter: requeueInterval}, nil
	}
	if refused(resource) {
		rLog.Debug("Skipping, since Altinn refused the resource as it is. Change the spec or add the resync "+
			"annotation to try again", "reason", readyReason(resource))
		return ctrl.Result{}, nil
	}

	if err := r.setFinalizer(ctx, resource); err != nil {
		return ctrl.Result{}, err
	}

	syncedBefore := syncedBefore(resource)
	syncCtx := ctrl.LoggerInto(ctx, ctrl.LoggerFrom(ctx).WithValues("wasInSync", inSync(resource)))
	result, syncErr := r.Altinn.Sync(syncCtx, resource.Spec.ResourceID, contentFrom(resource.Spec))
	driftChanged := r.noteDrift(resource, result.Overwritten, syncedBefore, syncErr)
	if err := r.report(ctx, resource, syncErr, driftChanged); err != nil {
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

// upToDate says whether the resource in Altinn matched the spec recently enough that Altinn need not be read again
func upToDate(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	lastSync := resource.Status.SynchronizationTime
	_, resync := resource.Annotations[resyncAnnotation]
	return inSync(resource) && lastSync != nil && time.Since(lastSync.Time) < staleSyncThreshold && !resync
}

// inSync says whether the resource in Altinn matched the current spec at the last sync
func inSync(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	ready := meta.FindStatusCondition(resource.Status.Conditions, readyCondition)
	return ready != nil && ready.Status == metav1.ConditionTrue && ready.ObservedGeneration == resource.Generation
}

// readyReason is the reason of the Ready condition, or "" when there is none
func readyReason(resource *altinnatorv1alpha1.MaskinportenSchemaResource) string {
	if ready := meta.FindStatusCondition(resource.Status.Conditions, readyCondition); ready != nil {
		return ready.Reason
	}
	return ""
}

// refused says whether Altinn will never take the resource as it is, and neither a new spec nor the resync annotation
// asks to try again
func refused(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	ready := meta.FindStatusCondition(resource.Status.Conditions, readyCondition)
	_, resync := resource.Annotations[resyncAnnotation]
	return ready != nil && ready.ObservedGeneration == resource.Generation && !resync &&
		slices.Contains([]string{reasonRejected, reasonTaken, reasonWithdrawn}, ready.Reason)
}

// syncedBefore says whether Altinn has matched the current spec, so that a difference now was made in Altinn.
// DriftCorrected is only set for a spec that was synced, and it shows that even when the last sync failed.
func syncedBefore(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	return inSync(resource) || driftNotedForThisSpec(resource)
}

func driftNotedForThisSpec(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	drift := meta.FindStatusCondition(resource.Status.Conditions, driftCondition)
	return drift != nil && drift.ObservedGeneration == resource.Generation
}

func (r *MaskinportenSchemaResourceReconciler) removeResyncAnnotation(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
) error {
	if _, ok := resource.Annotations[resyncAnnotation]; !ok {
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

// withdraw withdraws the resource in Altinn when the deletionPolicy says so, since Altinn does not allow deleting it,
// and then lets the MaskinportenSchemaResource go. It keeps the finalizer when withdrawing fails, and returns an error
// only when trying again may help.
func (r *MaskinportenSchemaResourceReconciler) withdraw(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
) error {
	rLog := log.GetLogger(ctx)
	if !controllerutil.ContainsFinalizer(resource, withdrawFinalizer) {
		rLog.Debug("Being deleted without the withdraw finalizer, so the resource is left in Altinn")
		return nil
	}
	// The deletionPolicy may have changed to Retain after the deletion started, for instance while Altinn was down
	if resource.Spec.DeletionPolicy == altinnatorv1alpha1.DeletionPolicyWithdraw {
		// Without this, a restart would send Altinn the withdrawal it already rejected
		if withdrawalRejected(resource) {
			rLog.Debug("Not withdrawing again, since Altinn rejected the withdrawal and the spec has not changed")
			return nil
		}
		_, err := r.Altinn.Withdraw(ctx, resource.Spec.ResourceID)
		if err != nil {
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
			// Altinn rejects the same withdrawal every time. A new spec, such as deletionPolicy Retain, tries again.
			if rejected {
				if updateErr == nil {
					rLog.Info("Altinn rejected the withdrawal, so it is not tried again. Change the spec to try again, "+
						"or set deletionPolicy Retain to let the MaskinportenSchemaResource go", "error", err.Error())
				}
				return updateErr
			}
			return errors.Join(err, updateErr)
		}
	} else {
		rLog.Debug("The deletionPolicy is no longer Withdraw, so the resource is left in Altinn")
	}
	controllerutil.RemoveFinalizer(resource, withdrawFinalizer)
	if err := r.Update(ctx, resource); err != nil {
		return fmt.Errorf("failed to remove finalizer: %w", err)
	}
	rLog.Debug("Removed the withdraw finalizer, so the MaskinportenSchemaResource can go")
	return nil
}

// withdrawalRejected says whether Altinn rejected withdrawing the resource as the spec is now
func withdrawalRejected(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	ready := meta.FindStatusCondition(resource.Status.Conditions, readyCondition)
	return ready != nil && ready.ObservedGeneration == resource.Generation && ready.Reason == reasonWithdrawRejected
}

// noteDrift shows changes made in Altinn that the sync overwrote, and returns whether the status changed. A difference
// found before the spec was synced comes from the spec changing, not from Altinn.
func (r *MaskinportenSchemaResourceReconciler) noteDrift(
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
	overwritten []string,
	syncedBefore bool,
	syncErr error,
) bool {
	drift := metav1.Condition{Type: driftCondition, ObservedGeneration: resource.Generation}
	switch {
	case syncedBefore && len(overwritten) > 0:
		drift.Status, drift.Reason = metav1.ConditionTrue, "ChangedInAltinn"
		drift.Message = "Overwrote changes made in Altinn to: " + strings.Join(overwritten, ", ")
		r.Recorder.Eventf(resource, nil, corev1.EventTypeWarning, drift.Reason, "Overwrite", "%s", drift.Message)
	case syncErr != nil && syncedBefore && !driftNotedForThisSpec(resource):
		// The failed sync sets Ready to False, and a resource synced by an older Altinnator has no DriftCorrected,
		// so without this the next try could not tell that the spec was synced before
		drift.Status, drift.Reason = metav1.ConditionUnknown, "NotChecked"
		drift.Message = "Could not compare Altinn with the spec at the last sync"
	case syncErr != nil || driftShownForThisSpec(resource):
		return false
	default:
		drift.Status, drift.Reason = metav1.ConditionFalse, "MatchesSpec"
		drift.Message = "Found no changes made in Altinn at the last sync"
	}
	return meta.SetStatusCondition(&resource.Status.Conditions, drift)
}

// driftShownForThisSpec says whether drift found for the current spec is still to be shown. A sync that follows a
// failed one cannot tell whether Altinn was changed, so it leaves the drift the failed one found.
func driftShownForThisSpec(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	drift := meta.FindStatusCondition(resource.Status.Conditions, driftCondition)
	return !inSync(resource) && drift != nil && drift.Status == metav1.ConditionTrue &&
		drift.ObservedGeneration == resource.Generation
}

// report returns err only when trying again may help
func (r *MaskinportenSchemaResourceReconciler) report(
	ctx context.Context,
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
	err error,
	statusChanged bool,
) error {
	ready := metav1.Condition{
		Type:               readyCondition,
		Status:             metav1.ConditionTrue,
		Reason:             "Synced",
		Message:            "The resource in Altinn matches the spec",
		ObservedGeneration: resource.Generation,
	}
	synced := err == nil
	switch {
	case errors.Is(err, altinn.ErrRejected):
		ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, reasonRejected, err.Error()
		err = nil
	case errors.Is(err, altinn.ErrTaken):
		ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, reasonTaken, err.Error()
		err = nil
	case errors.Is(err, mps.ErrWithdrawn):
		ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, reasonWithdrawn, err.Error()
		err = nil
	case err != nil:
		ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, "Failed", err.Error()
	}
	if synced {
		now := metav1.Now()
		resource.Status.SynchronizationTime = &now
	}
	if !meta.SetStatusCondition(&resource.Status.Conditions, ready) && !synced && !statusChanged {
		return err
	}
	return errors.Join(err, r.Status().Update(ctx, resource))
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
