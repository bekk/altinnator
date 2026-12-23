package controller

import (
	"slices"
	"time"

	altinnatorv1alpha1 "github.com/kartverket/altinnator/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// action is what a reconcile is to do with a MaskinportenSchemaResource
type action string

const (
	// Make the resource in Altinn match the spec
	actionSync action = "Sync"
	// Altinn matched the spec recently enough that it need not be read again
	actionSkipUpToDate action = "SkipUpToDate"
	// Altinn will never take the resource as it is
	actionSkipRefused action = "SkipRefused"

	// Withdraw the resource in Altinn, and then let the MaskinportenSchemaResource go
	actionWithdraw action = "Withdraw"
	// Altinn will never take the withdrawal, so the MaskinportenSchemaResource stays until its spec changes
	actionSkipWithdrawRejected action = "SkipWithdrawRejected"
	// Leave the resource in Altinn, and remove the finalizer so the MaskinportenSchemaResource can go
	actionLetGo action = "LetGo"
	// Being deleted with no finalizer of ours, so there is nothing to do
	actionLeave action = "Leave"
)

// decide says what to do with the resource, from only what the cluster knows about it
func decide(resource *altinnatorv1alpha1.MaskinportenSchemaResource, now time.Time) action {
	if !resource.DeletionTimestamp.IsZero() {
		return decideDeletion(resource)
	}
	switch {
	case upToDate(resource, now):
		return actionSkipUpToDate
	case refused(resource):
		return actionSkipRefused
	default:
		return actionSync
	}
}

func decideDeletion(resource *altinnatorv1alpha1.MaskinportenSchemaResource) action {
	switch {
	case !controllerutil.ContainsFinalizer(resource, withdrawFinalizer):
		return actionLeave
	// The deletionPolicy may have changed to Retain after the deletion started, for instance while Altinn was down
	case resource.Spec.DeletionPolicy != altinnatorv1alpha1.DeletionPolicyWithdraw:
		return actionLetGo
	// Without this, a restart would send Altinn the withdrawal it already rejected
	case withdrawalRejected(resource):
		return actionSkipWithdrawRejected
	default:
		return actionWithdraw
	}
}

// upToDate says whether the resource in Altinn matched the spec recently enough that Altinn need not be read again
func upToDate(resource *altinnatorv1alpha1.MaskinportenSchemaResource, now time.Time) bool {
	lastSync := resource.Status.SynchronizationTime
	return inSync(resource) && lastSync != nil && now.Sub(lastSync.Time) < staleSyncThreshold &&
		!resyncRequested(resource)
}

// refused says whether Altinn will never take the resource as it is, and neither a new spec nor the resync annotation
// asks to try again
func refused(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	ready := readyForThisSpec(resource)
	return ready != nil && !resyncRequested(resource) &&
		slices.Contains([]string{reasonRejected, reasonTaken, reasonWithdrawn}, ready.Reason)
}

// withdrawalRejected says whether Altinn rejected withdrawing the resource as the spec is now
func withdrawalRejected(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	ready := readyForThisSpec(resource)
	return ready != nil && ready.Reason == reasonWithdrawRejected
}

// inSync says whether the resource in Altinn matched the current spec at the last sync
func inSync(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	ready := readyForThisSpec(resource)
	return ready != nil && ready.Status == metav1.ConditionTrue
}

// readyForThisSpec is the Ready condition, or nil when there is none or it is about an earlier spec
func readyForThisSpec(resource *altinnatorv1alpha1.MaskinportenSchemaResource) *metav1.Condition {
	ready := meta.FindStatusCondition(resource.Status.Conditions, readyCondition)
	if ready == nil || ready.ObservedGeneration != resource.Generation {
		return nil
	}
	return ready
}

func resyncRequested(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	_, ok := resource.Annotations[resyncAnnotation]
	return ok
}
