package and

import (
	"context"

	"github.com/stackrox/rox/pkg/errorhelpers"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/grpc/authz"
)

var _ authz.Authorizer = (*and)(nil)

type and struct {
	authorizers []authz.Authorizer
}

// EnrichContext returns the input context unchanged.
func (a *and) EnrichContext(ctx context.Context, fullMethodName string) context.Context {
	newCtx := ctx
	for _, subAuthorizer := range a.authorizers {
		newCtx = subAuthorizer.EnrichContext(newCtx, fullMethodName)
	}
	return newCtx
}

func (a *and) Authorized(ctx context.Context, fullMethodName string) error {
	var errors []error
	for _, a := range a.authorizers {
		if err := a.Authorized(ctx, fullMethodName); err != nil {
			errors = append(errors, err)
		}
	}
	if len(errors) != 0 {
		return errox.NotAuthorized.CausedBy(errorhelpers.NewErrorListWithErrors("some authorizer could not authorize this request:", errors).String())
	}
	return nil
}

// And creates an Authorizer that succeeds if all of the provided Authorizers succeed.
func And(authorizers ...authz.Authorizer) authz.Authorizer {
	return &and{
		authorizers: authorizers,
	}
}
