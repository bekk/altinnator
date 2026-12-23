package controller

import (
	"errors"
	"strings"
	"time"

	altinnatorv1alpha1 "github.com/kartverket/altinnator/api/v1alpha1"
	"github.com/kartverket/altinnator/internal/mps"
	"github.com/kartverket/altinnator/pkg/altinn"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Reason for DriftCorrected, and for the event, when changes made in Altinn were overwritten
const reasonChangedInAltinn = "ChangedInAltinn"

// recorded is what recordSync found out about a sync
type recorded struct {
	// Whether the status changed, so that it must be saved
	changed bool
	// Whether trying again may help
	retry bool
	// Says which changes made in Altinn the sync overwrote, or "" when there were none
	drift string
}

// recordSync shows in the status how the sync went, without saving it
func recordSync(
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
	result mps.Result,
	syncErr error,
	now time.Time,
) recorded {
	// Whether a difference is drift depends on how Ready was before this sync, so Ready is set last
	drift, driftChanged := recordDrift(resource, result.Overwritten, syncErr, now)
	readyChanged, retry := recordReady(resource, syncErr, now)
	if syncErr == nil {
		resource.Status.SynchronizationTime = &metav1.Time{Time: now}
	}
	return recorded{changed: syncErr == nil || readyChanged || driftChanged, retry: retry, drift: drift}
}

// recordDrift shows changes made in Altinn that the sync overwrote. A difference found before the spec was synced comes
// from the spec changing, not from Altinn.
func recordDrift(
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
	overwritten []string,
	syncErr error,
	now time.Time,
) (message string, changed bool) {
	drift := metav1.Condition{
		Type:               driftCondition,
		ObservedGeneration: resource.Generation,
		LastTransitionTime: metav1.NewTime(now),
	}
	syncedBefore := syncedBefore(resource)
	switch {
	case syncedBefore && len(overwritten) > 0:
		message = "Overwrote changes made in Altinn to: " + strings.Join(overwritten, ", ")
		drift.Status, drift.Reason, drift.Message = metav1.ConditionTrue, reasonChangedInAltinn, message
	case syncErr != nil && syncedBefore && driftForThisSpec(resource) == nil:
		// The failed sync sets Ready to False, and a resource synced by an older Altinnator has no DriftCorrected,
		// so without this the next try could not tell that the spec was synced before
		drift.Status, drift.Reason = metav1.ConditionUnknown, "NotChecked"
		drift.Message = "Could not compare Altinn with the spec at the last sync"
	case syncErr != nil || driftStillToShow(resource):
		return "", false
	default:
		drift.Status, drift.Reason = metav1.ConditionFalse, "MatchesSpec"
		drift.Message = "Found no changes made in Altinn at the last sync"
	}
	return message, meta.SetStatusCondition(&resource.Status.Conditions, drift)
}

// recordReady shows whether the resource in Altinn matches the spec, and says whether trying again may help
func recordReady(
	resource *altinnatorv1alpha1.MaskinportenSchemaResource,
	syncErr error,
	now time.Time,
) (changed, retry bool) {
	ready := metav1.Condition{
		Type:               readyCondition,
		Status:             metav1.ConditionTrue,
		Reason:             "Synced",
		Message:            "The resource in Altinn matches the spec",
		ObservedGeneration: resource.Generation,
		LastTransitionTime: metav1.NewTime(now),
	}
	if syncErr != nil {
		ready.Status, ready.Message = metav1.ConditionFalse, syncErr.Error()
		switch {
		case errors.Is(syncErr, altinn.ErrRejected):
			ready.Reason = reasonRejected
		case errors.Is(syncErr, altinn.ErrTaken):
			ready.Reason = reasonTaken
		case errors.Is(syncErr, mps.ErrWithdrawn):
			ready.Reason = reasonWithdrawn
		default:
			ready.Reason, retry = "Failed", true
		}
	}
	return meta.SetStatusCondition(&resource.Status.Conditions, ready), retry
}

// syncedBefore says whether Altinn has matched the current spec, so that a difference now was made in Altinn.
// DriftCorrected is only set for a spec that was synced, and it shows that even when the last sync failed.
func syncedBefore(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	return inSync(resource) || driftForThisSpec(resource) != nil
}

// driftStillToShow says whether drift found for the current spec is still to be shown. A sync that follows a failed one
// cannot tell whether Altinn was changed, so it leaves the drift the failed one found.
func driftStillToShow(resource *altinnatorv1alpha1.MaskinportenSchemaResource) bool {
	drift := driftForThisSpec(resource)
	return !inSync(resource) && drift != nil && drift.Status == metav1.ConditionTrue
}

// driftForThisSpec is the DriftCorrected condition, or nil when there is none or it is about an earlier spec
func driftForThisSpec(resource *altinnatorv1alpha1.MaskinportenSchemaResource) *metav1.Condition {
	drift := meta.FindStatusCondition(resource.Status.Conditions, driftCondition)
	if drift == nil || drift.ObservedGeneration != resource.Generation {
		return nil
	}
	return drift
}
