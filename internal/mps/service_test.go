package mps_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/kartverket/altinnator/internal/mps"
	"github.com/kartverket/altinnator/pkg/altinn"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const id = "acme-example-api"

// fakeRegistry answers as it is set up to, and keeps the writes it is asked for in order
type fakeRegistry struct {
	inAltinn  *altinn.MaskinportenSchema
	hasPolicy bool
	// Whether withdrawing writes to Altinn
	withdraws bool

	getErr, createErr, updateErr, policyCheckErr, policyErr, withdrawErr error

	writes  []string
	content altinn.MaskinportenSchemaContent
}

var _ altinn.ResourceRegistry = (*fakeRegistry)(nil)

func (f *fakeRegistry) GetMaskinportenSchema(_ context.Context, id string) (*altinn.MaskinportenSchema, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.inAltinn == nil {
		return nil, fmt.Errorf("resource %s: %w", id, altinn.ErrNotFound)
	}
	return f.inAltinn, nil
}

func (f *fakeRegistry) CreateMaskinportenSchema(
	_ context.Context, id string, content altinn.MaskinportenSchemaContent,
) error {
	f.writes, f.content = append(f.writes, "create "+id), content
	return f.createErr
}

func (f *fakeRegistry) UpdateMaskinportenSchema(
	_ context.Context, id string, content altinn.MaskinportenSchemaContent,
) error {
	f.writes, f.content = append(f.writes, "update "+id), content
	return f.updateErr
}

func (f *fakeRegistry) HasMaskinportenSchemaPolicy(context.Context, string) (bool, error) {
	return f.hasPolicy, f.policyCheckErr
}

func (f *fakeRegistry) SetMaskinportenSchemaPolicy(_ context.Context, id string) error {
	f.writes = append(f.writes, "set policy "+id)
	return f.policyErr
}

func (f *fakeRegistry) WithdrawMaskinportenSchema(_ context.Context, id string) (bool, error) {
	f.writes = append(f.writes, "withdraw "+id)
	return f.withdraws && f.withdrawErr == nil, f.withdrawErr
}

var _ = Describe("Service", func() {
	const (
		create    = "create " + id
		update    = "update " + id
		setPolicy = "set policy " + id
	)
	errAltinnDown := errors.New("responded 503")
	want := altinn.MaskinportenSchemaContent{
		Scopes: []string{"acme:example"},
		Title:  altinn.MultilingualText{En: "Example API", Nb: "Eksempel-API", Nn: "Eksempel-API"},
	}

	var registry *fakeRegistry
	BeforeEach(func() { registry = &fakeRegistry{} })

	matching := func() {
		registry.inAltinn = &altinn.MaskinportenSchema{ResourceID: id, Scopes: want.Scopes, Title: want.Title}
		registry.hasPolicy = true
	}
	differing := func() {
		matching()
		registry.inAltinn.Title.Nb = "Endret i Altinn"
	}

	DescribeTable("Sync writes only what differs, and says what it wrote",
		func(setUp func(), wantResult mps.Result, wantWrites []string) {
			setUp()

			result, err := mps.NewService(registry).Sync(context.Background(), id, want)

			Expect(err).NotTo(HaveOccurred())
			Expect(result).To(Equal(wantResult))
			Expect(registry.writes).To(Equal(wantWrites))
			if len(wantWrites) > 0 && wantWrites[0] != setPolicy {
				Expect(registry.content).To(Equal(want))
			}
		},
		Entry("nothing when all matches", matching, mps.Result{}, nil),
		Entry("a new resource and its policy", func() {}, mps.Result{Created: true}, []string{create, setPolicy}),
		Entry("the content", differing, mps.Result{Overwritten: []string{"title"}}, []string{update}),
		Entry("the policy", func() {
			matching()
			registry.hasPolicy = false
		}, mps.Result{Overwritten: []string{"policy"}}, []string{setPolicy}),
		Entry("the content and the policy", func() {
			differing()
			registry.hasPolicy = false
		}, mps.Result{Overwritten: []string{"title", "policy"}}, []string{update, setPolicy}),
	)

	DescribeTable("Sync stops at the first step that fails, and says what it wrote before that",
		func(setUp func(), wantErr error, wantResult mps.Result, wantWrites []string) {
			setUp()

			result, err := mps.NewService(registry).Sync(context.Background(), id, want)

			Expect(err).To(MatchError(wantErr))
			Expect(result).To(Equal(wantResult))
			Expect(registry.writes).To(Equal(wantWrites))
		},
		Entry("reading the resource", func() { registry.getErr = errAltinnDown }, errAltinnDown, mps.Result{}, nil),
		Entry("a resource that is not ours", func() { registry.getErr = altinn.ErrTaken },
			altinn.ErrTaken, mps.Result{}, nil),
		Entry("a resource withdrawn in Altinn", func() {
			differing()
			registry.inAltinn.Status = "Withdrawn"
			registry.hasPolicy = false
		}, mps.ErrWithdrawn, mps.Result{}, nil),
		Entry("a resource withdrawn in Altinn that otherwise matches", func() {
			matching()
			registry.inAltinn.Status = "Withdrawn"
			registry.hasPolicy = false
		}, mps.ErrWithdrawn, mps.Result{}, nil),
		Entry("creating", func() { registry.createErr = altinn.ErrRejected },
			altinn.ErrRejected, mps.Result{}, []string{create}),
		Entry("updating", func() {
			differing()
			registry.updateErr = altinn.ErrRejected
		}, altinn.ErrRejected, mps.Result{}, []string{update}),
		Entry("checking the policy after an update", func() {
			differing()
			registry.policyCheckErr = errAltinnDown
		}, errAltinnDown, mps.Result{Overwritten: []string{"title"}}, []string{update}),
		Entry("setting the policy after an update", func() {
			differing()
			registry.hasPolicy, registry.policyErr = false, errAltinnDown
		}, errAltinnDown, mps.Result{Overwritten: []string{"title"}}, []string{update, setPolicy}),
		Entry("setting the policy of a new resource", func() { registry.policyErr = errAltinnDown },
			errAltinnDown, mps.Result{Created: true}, []string{create, setPolicy}),
	)

	DescribeTable("Withdraw says whether it wrote, and has no error when there is nothing of ours",
		func(withdraws bool, withdrawErr error, wantWithdrew bool, wantErr error) {
			registry.withdraws, registry.withdrawErr = withdraws, withdrawErr

			withdrew, err := mps.NewService(registry).Withdraw(context.Background(), id)

			if wantErr == nil {
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(err).To(MatchError(wantErr))
			}
			Expect(withdrew).To(Equal(wantWithdrew))
			Expect(registry.writes).To(Equal([]string{"withdraw " + id}))
		},
		Entry("withdrawn now", true, nil, true, nil),
		Entry("withdrawn already", false, nil, false, nil),
		Entry("not in Altinn", false, altinn.ErrNotFound, false, nil),
		Entry("taken by another", false, altinn.ErrTaken, false, nil),
		Entry("rejected", false, altinn.ErrRejected, false, altinn.ErrRejected),
		Entry("Altinn is down", false, errAltinnDown, false, errAltinnDown),
	)
})
