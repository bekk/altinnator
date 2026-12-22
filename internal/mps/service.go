// Package mps keeps MaskinportenSchema resources in Altinn as they are wanted. It knows nothing about Kubernetes.
package mps

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/kartverket/altinnator/pkg/altinn"
	"github.com/kartverket/altinnator/pkg/log"
)

// Altinn's status for a resource that is not visible and cannot be delegated
const statusWithdrawn = "Withdrawn"

// ErrWithdrawn is permanent, since a withdrawn resource can never be used again
var ErrWithdrawn = errors.New("withdrawn in Altinn, so can not be changed")

// Service makes MaskinportenSchema resources in Altinn match what is wanted
type Service struct{ registry altinn.ResourceRegistry }

func NewService(registry altinn.ResourceRegistry) *Service {
	return &Service{registry: registry}
}

// Result is what Sync wrote to Altinn
type Result struct {
	// Created says that Altinn had no resource with the id
	Created bool
	// Overwritten names, as in the spec, what differed in a resource that was already in Altinn, with "policy" for
	// its policy. Whether that was a change made in Altinn or a new spec is for the caller to know.
	Overwritten []string
}

// Sync makes the resource in Altinn and its policy match what is wanted, and writes only what differs. The Result
// also holds what was written when a later step fails. It fails with ErrWithdrawn, and changes nothing, when the
// resource is withdrawn, and otherwise with the errors of altinn.ResourceRegistry.
func (s *Service) Sync(ctx context.Context, id string, want altinn.MaskinportenSchemaContent) (Result, error) {
	result, err := s.syncContent(ctx, id, want)
	if err != nil {
		return result, err
	}
	policySet, err := s.syncPolicy(ctx, id)
	if err != nil {
		return result, err
	}
	// A new resource gets its policy as part of being created
	if policySet && !result.Created {
		result.Overwritten = append(result.Overwritten, "policy")
	}
	return result, nil
}

func (s *Service) syncContent(
	ctx context.Context, id string, want altinn.MaskinportenSchemaContent,
) (Result, error) {
	rLog := log.GetLogger(ctx)
	have, err := s.registry.GetMaskinportenSchema(ctx, id)
	if errors.Is(err, altinn.ErrNotFound) {
		if err := s.registry.CreateMaskinportenSchema(ctx, id, want); err != nil {
			return Result{}, err
		}
		rLog.Info("Created the resource in Altinn")
		return Result{Created: true}, nil
	}
	if err != nil {
		return Result{}, err
	}
	if have.Status == statusWithdrawn {
		return Result{}, fmt.Errorf("resource %s: %w", id, ErrWithdrawn)
	}

	changed := changedFields(want, have)
	if len(changed) == 0 {
		rLog.Debug("The resource in Altinn matches the spec")
		return Result{}, nil
	}
	if err := s.registry.UpdateMaskinportenSchema(ctx, id, want); err != nil {
		return Result{}, err
	}
	rLog.Info("Updated the resource in Altinn", "fields", changed)
	return Result{Overwritten: changed}, nil
}

// syncPolicy says whether it set the policy. Altinn logs every policy written as a change, so it is only written when
// it differs.
func (s *Service) syncPolicy(ctx context.Context, id string) (bool, error) {
	rLog := log.GetLogger(ctx)
	hasPolicy, err := s.registry.HasMaskinportenSchemaPolicy(ctx, id)
	if err != nil {
		return false, err
	}
	if hasPolicy {
		rLog.Debug("The policy in Altinn is the one every MaskinportenSchema gets")
		return false, nil
	}
	if err := s.registry.SetMaskinportenSchemaPolicy(ctx, id); err != nil {
		return false, err
	}
	rLog.Info("Set the policy in Altinn")
	return true, nil
}

// Withdraw withdraws the resource in Altinn, since Altinn does not allow deleting it, and says whether it wrote to
// Altinn. Having nothing of ours to withdraw is no error. It fails with altinn.ErrRejected when Altinn will not take
// the withdrawal.
func (s *Service) Withdraw(ctx context.Context, id string) (withdrew bool, err error) {
	rLog := log.GetLogger(ctx)
	withdrew, err = s.registry.WithdrawMaskinportenSchema(ctx, id)
	switch {
	case errors.Is(err, altinn.ErrNotFound) || errors.Is(err, altinn.ErrTaken):
		rLog.Debug("There is nothing of ours to withdraw in Altinn", "error", err.Error())
		return false, nil
	case err != nil:
		return false, err
	case withdrew:
		rLog.Info("Withdrew the resource in Altinn")
	default:
		rLog.Debug("The resource is already withdrawn in Altinn, so nothing is written")
	}
	return withdrew, nil
}

// changedFields names, as in the spec, the fields that differ in Altinn. slices.Equal counts a missing list and an
// empty one as the same, so an empty list from Altinn is no change.
func changedFields(want altinn.MaskinportenSchemaContent, have *altinn.MaskinportenSchema) []string {
	var changed []string
	for _, field := range []struct {
		name    string
		differs bool
	}{
		{"scopes", !slices.Equal(want.Scopes, have.Scopes)},
		{"title", want.Title != have.Title},
		{"description", want.Description != have.Description},
		{"delegationDescription", want.DelegationDescription != have.DelegationDescription},
		{"homepage", want.Homepage != have.Homepage},
		{"contactPoints", !slices.Equal(want.ContactPoints, have.ContactPoints)},
		{"keywords", !slices.Equal(want.Keywords, have.Keywords)},
	} {
		if field.differs {
			changed = append(changed, field.name)
		}
	}
	return changed
}
