package controller

import (
	"errors"
	"fmt"
	"time"

	altinnatorv1alpha1 "github.com/kartverket/altinnator/api/v1alpha1"
	"github.com/kartverket/altinnator/internal/mps"
	"github.com/kartverket/altinnator/pkg/altinn"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var _ = Describe("recordSync", func() {
	const generation = 2
	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	errAltinnDown := errors.New("responded 503")
	overwrote := mps.Result{Overwritten: []string{"title", "policy"}}
	const driftMessage = "Overwrote changes made in Altinn to: title, policy"

	condition := func(kind string, status metav1.ConditionStatus, observedGeneration int64) metav1.Condition {
		return metav1.Condition{Type: kind, Status: status, Reason: "Before", ObservedGeneration: observedGeneration}
	}
	synced := condition(readyCondition, metav1.ConditionTrue, generation)
	failed := condition(readyCondition, metav1.ConditionFalse, generation)
	syncedEarlierSpec := condition(readyCondition, metav1.ConditionTrue, generation-1)
	noDrift := condition(driftCondition, metav1.ConditionFalse, generation)
	drift := condition(driftCondition, metav1.ConditionTrue, generation)
	notChecked := condition(driftCondition, metav1.ConditionUnknown, generation)
	driftEarlierSpec := condition(driftCondition, metav1.ConditionTrue, generation-1)

	resourceWith := func(before ...metav1.Condition) *altinnatorv1alpha1.MaskinportenSchemaResource {
		return &altinnatorv1alpha1.MaskinportenSchemaResource{
			ObjectMeta: metav1.ObjectMeta{Generation: generation},
			Status:     altinnatorv1alpha1.MaskinportenSchemaResourceStatus{Conditions: before},
		}
	}

	type conditions = []metav1.Condition

	// wantReason is "Before" when DriftCorrected is to be left as it was, and "" when there is to be none
	DescribeTable("shows drift only for a spec that was synced before",
		func(before conditions, result mps.Result, syncErr error, wantReason string) {
			resource := resourceWith(before...)

			got := recordSync(resource, result, syncErr, now)

			reason := ""
			if after := meta.FindStatusCondition(resource.Status.Conditions, driftCondition); after != nil {
				reason = after.Reason
			}
			Expect(reason).To(Equal(wantReason))
			if wantReason == reasonChangedInAltinn {
				Expect(got.drift).To(Equal(driftMessage))
				Expect(got.changed).To(BeTrue())
			} else {
				Expect(got.drift).To(BeEmpty())
			}
		},
		Entry("overwrote, synced before", conditions{synced}, overwrote, nil, reasonChangedInAltinn),
		Entry("overwrote, never synced", nil, overwrote, nil, "MatchesSpec"),
		Entry("overwrote, an earlier spec synced", conditions{syncedEarlierSpec, driftEarlierSpec}, overwrote, nil,
			"MatchesSpec"),
		Entry("overwrote before failing", conditions{synced}, overwrote, errAltinnDown, reasonChangedInAltinn),
		Entry("overwrote when trying again after a failed check", conditions{failed, noDrift}, overwrote, nil,
			reasonChangedInAltinn),
		Entry("overwrote when trying again after a first failed check", conditions{failed, notChecked}, overwrote, nil,
			reasonChangedInAltinn),
		Entry("created again", conditions{synced}, mps.Result{Created: true}, nil, "MatchesSpec"),

		Entry("matched after drift", conditions{synced, drift}, mps.Result{}, nil, "MatchesSpec"),
		Entry("matched when trying again after drift and a failure", conditions{failed, drift}, mps.Result{}, nil,
			"Before"),
		Entry("matched after drift for an earlier spec", conditions{failed, driftEarlierSpec}, mps.Result{}, nil,
			"MatchesSpec"),

		Entry("failed, synced without DriftCorrected", conditions{synced}, mps.Result{}, errAltinnDown, "NotChecked"),
		Entry("failed, synced with DriftCorrected", conditions{synced, noDrift}, mps.Result{}, errAltinnDown, "Before"),
		Entry("failed, never synced", nil, mps.Result{}, errAltinnDown, ""),
	)

	DescribeTable("shows how the sync went, and whether to try again",
		func(syncErr error, wantReason string, wantRetry bool) {
			resource := resourceWith()

			got := recordSync(resource, mps.Result{}, syncErr, now)

			ready := meta.FindStatusCondition(resource.Status.Conditions, readyCondition)
			Expect(ready).NotTo(BeNil())
			Expect(ready.Status).To(Equal(metav1.ConditionFalse))
			Expect(ready.Reason).To(Equal(wantReason))
			Expect(ready.Message).To(Equal(syncErr.Error()))
			Expect(ready.ObservedGeneration).To(Equal(int64(generation)))
			Expect(got).To(Equal(recorded{changed: true, retry: wantRetry}))
			Expect(resource.Status.SynchronizationTime).To(BeNil())
		},
		Entry("rejected", fmt.Errorf("creating: %w", altinn.ErrRejected), reasonRejected, false),
		Entry("taken", fmt.Errorf("reading: %w", altinn.ErrTaken), reasonTaken, false),
		Entry("withdrawn", fmt.Errorf("reading: %w", mps.ErrWithdrawn), reasonWithdrawn, false),
		Entry("forbidden", fmt.Errorf("creating: %w", altinn.ErrForbidden), "Failed", true),
		Entry("Altinn is down", errAltinnDown, "Failed", true),
	)

	It("records when it synced, also when nothing else changed", func() {
		resource := resourceWith()
		recordSync(resource, mps.Result{}, nil, now.Add(-time.Hour))

		got := recordSync(resource, mps.Result{}, nil, now)

		Expect(got).To(Equal(recorded{changed: true}))
		Expect(resource.Status.SynchronizationTime.Time).To(Equal(now))
		Expect(meta.IsStatusConditionTrue(resource.Status.Conditions, readyCondition)).To(BeTrue())
	})

	It("finds nothing to save when it fails the same way again", func() {
		resource := resourceWith()
		recordSync(resource, mps.Result{}, errAltinnDown, now)

		Expect(recordSync(resource, mps.Result{}, errAltinnDown, now)).To(Equal(recorded{retry: true}))
	})
})
