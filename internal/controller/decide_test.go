package controller

import (
	"time"

	altinnatorv1alpha1 "github.com/kartverket/altinnator/api/v1alpha1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var _ = Describe("decide", func() {
	const generation = 2
	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)

	type change func(*altinnatorv1alpha1.MaskinportenSchemaResource)

	ready := func(status metav1.ConditionStatus, reason string, observedGeneration int64) change {
		return func(resource *altinnatorv1alpha1.MaskinportenSchemaResource) {
			resource.Status.Conditions = []metav1.Condition{{
				Type: readyCondition, Status: status, Reason: reason, ObservedGeneration: observedGeneration,
			}}
		}
	}
	synced := ready(metav1.ConditionTrue, "Synced", generation)
	failed := func(reason string) change { return ready(metav1.ConditionFalse, reason, generation) }
	failedForEarlierSpec := func(reason string) change {
		return ready(metav1.ConditionFalse, reason, generation-1)
	}
	lastSync := func(age time.Duration) change {
		return func(resource *altinnatorv1alpha1.MaskinportenSchemaResource) {
			resource.Status.SynchronizationTime = &metav1.Time{Time: now.Add(-age)}
		}
	}
	resync := func(resource *altinnatorv1alpha1.MaskinportenSchemaResource) {
		resource.Annotations = map[string]string{resyncAnnotation: ""}
	}
	deleted := func(resource *altinnatorv1alpha1.MaskinportenSchemaResource) {
		resource.DeletionTimestamp = &metav1.Time{Time: now}
	}
	finalizer := func(resource *altinnatorv1alpha1.MaskinportenSchemaResource) {
		resource.Finalizers = []string{withdrawFinalizer}
	}
	policy := func(policy altinnatorv1alpha1.DeletionPolicy) change {
		return func(resource *altinnatorv1alpha1.MaskinportenSchemaResource) {
			resource.Spec.DeletionPolicy = policy
		}
	}
	withdraw := policy(altinnatorv1alpha1.DeletionPolicyWithdraw)
	retain := policy(altinnatorv1alpha1.DeletionPolicyRetain)

	DescribeTable("picks what to do",
		func(want action, changes ...change) {
			resource := &altinnatorv1alpha1.MaskinportenSchemaResource{
				ObjectMeta: metav1.ObjectMeta{Generation: generation},
			}
			for _, change := range changes {
				change(resource)
			}

			Expect(decide(resource, now)).To(Equal(want))
		},
		Entry("new", actionSync),
		Entry("synced recently", actionSkipUpToDate, synced, lastSync(time.Hour)),
		Entry("synced just under 7 days ago", actionSkipUpToDate, synced, lastSync(staleSyncThreshold-time.Second)),
		Entry("synced 7 days ago", actionSync, synced, lastSync(staleSyncThreshold)),
		Entry("synced at an unknown time", actionSync, synced),
		Entry("synced recently, with the resync annotation", actionSync, synced, lastSync(time.Hour), resync),
		Entry("an earlier spec synced recently", actionSync,
			ready(metav1.ConditionTrue, "Synced", generation-1), lastSync(time.Hour)),
		Entry("failed in a way that may pass", actionSync, failed("Failed"), lastSync(time.Hour)),

		Entry("rejected", actionSkipRefused, failed(reasonRejected)),
		Entry("taken", actionSkipRefused, failed(reasonTaken)),
		Entry("withdrawn in Altinn", actionSkipRefused, failed(reasonWithdrawn)),
		Entry("rejected, with the resync annotation", actionSync, failed(reasonRejected), resync),
		Entry("an earlier spec rejected", actionSync, failedForEarlierSpec(reasonRejected)),

		Entry("deleted without the finalizer", actionLeave, deleted, withdraw),
		Entry("deleted, to be withdrawn", actionWithdraw, deleted, finalizer, withdraw),
		Entry("deleted while up to date", actionWithdraw, deleted, finalizer, withdraw, synced, lastSync(time.Hour)),
		Entry("deleted while refused", actionWithdraw, deleted, finalizer, withdraw, failed(reasonRejected)),
		Entry("deleted, after withdrawing failed in a way that may pass", actionWithdraw,
			deleted, finalizer, withdraw, failed("WithdrawFailed")),
		Entry("deleted, after the withdrawal was rejected", actionSkipWithdrawRejected,
			deleted, finalizer, withdraw, failed(reasonWithdrawRejected)),
		Entry("deleted, after the withdrawal was rejected for an earlier spec", actionWithdraw,
			deleted, finalizer, withdraw, failedForEarlierSpec(reasonWithdrawRejected)),
		Entry("deleted, with the deletionPolicy changed to Retain", actionLetGo, deleted, finalizer, retain),
		Entry("deleted, with the deletionPolicy changed to Retain after the withdrawal was rejected", actionLetGo,
			deleted, finalizer, retain, failedForEarlierSpec(reasonWithdrawRejected)),
	)
})
