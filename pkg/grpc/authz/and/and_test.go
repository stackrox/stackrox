package and

import (
	"context"
	"errors"
	"testing"

	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/grpc/authz"
	"github.com/stackrox/rox/pkg/grpc/authz/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnd_Authorized(t *testing.T) {
	customErr := errors.New("custom error")

	tests := map[string]struct {
		authorizers []authz.Authorizer
		wantErr     error
	}{
		"no authorizers": {
			authorizers: nil,
		},
		"single authorizer allows": {
			authorizers: []authz.Authorizer{testutils.Allow(t)},
		},
		"single authorizer denies": {
			authorizers: []authz.Authorizer{testutils.Deny(t)},
			wantErr:     errox.NotAuthorized,
		},
		"all authorizers allow": {
			authorizers: []authz.Authorizer{testutils.Allow(t), testutils.Allow(t), testutils.Allow(t)},
		},
		"all authorizers deny": {
			authorizers: []authz.Authorizer{testutils.Deny(t), testutils.Deny(t), testutils.Deny(t)},
			wantErr:     errox.NotAuthorized,
		},
		"first denies, second allows": {
			authorizers: []authz.Authorizer{testutils.Deny(t), testutils.Allow(t)},
			wantErr:     errox.NotAuthorized,
		},
		"first allows, second denies": {
			authorizers: []authz.Authorizer{testutils.Allow(t), testutils.Deny(t)},
			wantErr:     errox.NotAuthorized,
		},
		"non-NotAuthorized error is wrapped in NotAuthorized": {
			authorizers: []authz.Authorizer{testutils.FixedAuthorizer(t, customErr)},
			wantErr:     errox.NotAuthorized,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(it *testing.T) {
			err := And(tt.authorizers...).Authorized(it.Context(), "/svc/Method")
			assert.ErrorIs(it, err, tt.wantErr)
		})
	}
}

// TestAnd_NoShortCircuit verifies all authorizers are evaluated regardless of failures.
func TestAnd_NoShortCircuit(t *testing.T) {
	second := testutils.NewRecordingAuthorizer(t)
	err := And(testutils.Deny(t), second).Authorized(context.Background(), "")
	assert.ErrorIs(t, err, errox.NotAuthorized)
	assert.Equal(t, 1, second.CallCount(), "second authorizer must be called even when first fails")
}

// TestAnd_ForwardsContextAndMethod verifies ctx and methodName reach each sub-authorizer.
func TestAnd_ForwardsContextAndMethod(t *testing.T) {
	ctx := context.WithValue(context.Background(), struct{ key string }{"k"}, "v")
	const method = "/some.Service/Method"

	rec := testutils.NewRecordingAuthorizer(t)
	err := And(rec).Authorized(ctx, method)

	assert.NoError(t, err)
	require.Equal(t, 1, rec.CallCount())
	assert.Equal(t, []context.Context{ctx}, rec.CallContexts())
	assert.Equal(t, []string{method}, rec.CallMethods())
}

// TestAnd_EnrichContext verifies EnrichContext is called on every child
// authorizer, with the context chained through them in order.
func TestAnd_EnrichContext(t *testing.T) {
	t.Run("no authorizers returns input context", func(it *testing.T) {
		ctx := context.WithValue(it.Context(), struct{ key string }{"k"}, "v")
		assert.Equal(it, ctx, And().EnrichContext(ctx, "/svc/Method"))
	})

	t.Run("all authorizers are called with context and method", func(it *testing.T) {
		ctx := context.WithValue(it.Context(), struct{ key string }{"k"}, "v")
		const method = "/some.Service/Method"
		first := testutils.NewRecordingAuthorizer(it)
		second := testutils.NewRecordingAuthorizer(it)

		And(first, second).EnrichContext(ctx, method)

		for name, rec := range map[string]testutils.RecordingAuthorizer{"first": first, "second": second} {
			assert.Equal(it, 1, rec.EnrichmentCallCount(), name+" authorizer must be called exactly once")
			assert.Equal(it, []context.Context{ctx}, rec.EnrichmentCallContexts())
			assert.Equal(it, []string{method}, rec.EnrichmentCallMethods())
		}
	})

	t.Run("context is chained through authorizers in order", func(it *testing.T) {
		ctx := context.WithValue(it.Context(), struct{ key string }{"k"}, "v")
		const method = "/some.Service/Method"
		rec := testutils.NewRecordingAuthorizer(it)

		enriched := And(testutils.NewEnrichingAuthorizer(it, struct{ key string }{"k"}, "enriched"), rec).
			EnrichContext(ctx, method)

		// The second authorizer must receive the context returned by the first,
		// and that context must be the overall result.
		assert.Equal(it, 1, rec.EnrichmentCallCount())
		assert.Equal(it, "enriched", rec.EnrichmentCallContexts()[0].Value(struct{ key string }{"k"}))
		assert.Equal(it, "enriched", enriched.Value(struct{ key string }{"k"}))
	})
}

func TestAnd_ReturnsAuthorizer(t *testing.T) {
	assert.NotNil(t, And())
}
