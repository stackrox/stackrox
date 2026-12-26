// Package testutils provides authorizer implementations for testing gRPC
// authorization code.
package testutils

import (
	"context"
	"testing"

	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/grpc/authz"
)

// fixedAuthorizer always returns the same preset error (nil = allow).
type fixedAuthorizer struct {
	Err error
}

var _ authz.Authorizer = fixedAuthorizer{}

// Authorized returns the preset error, or nil if none was set.
func (f fixedAuthorizer) Authorized(context.Context, string) error {
	return f.Err
}

func (f fixedAuthorizer) EnrichContext(ctx context.Context, _ string) context.Context { return ctx }

// FixedAuthorizer returns an Authorizer that always returns the given error
// (nil = allow). The testing.TB parameter is ignored.
func FixedAuthorizer(_ testing.TB, fixedError error) authz.Authorizer {
	return fixedAuthorizer{Err: fixedError}
}

// Allow returns an Authorizer that authorizes every request.
// The testing.TB parameter is ignored.
func Allow(_ testing.TB) authz.Authorizer {
	return fixedAuthorizer{}
}

// Deny returns an Authorizer that denies every request.
// The testing.TB parameter is ignored.
func Deny(_ testing.TB) authz.Authorizer {
	return fixedAuthorizer{Err: errox.NotAuthorized}
}

// enrichingAuthorizer is an Authorizer whose EnrichContext adds a value to
// the context, making context chaining observable.
type enrichingAuthorizer struct {
	Key, Val any
}

var _ authz.Authorizer = enrichingAuthorizer{}

// Authorized allows every request.
func (enrichingAuthorizer) Authorized(context.Context, string) error { return nil }

// EnrichContext returns a context with the preset value added.
func (e enrichingAuthorizer) EnrichContext(ctx context.Context, _ string) context.Context {
	return context.WithValue(ctx, e.Key, e.Val)
}

// NewEnrichingAuthorizer returns an Authorizer whose EnrichContext adds the
// given key/value pair to the context. The testing.TB parameter is ignored.
func NewEnrichingAuthorizer(_ testing.TB, key, val any) authz.Authorizer {
	return enrichingAuthorizer{Key: key, Val: val}
}

// RecordingAuthorizer is an Authorizer that captures every Authorized call
// for inspection.
type RecordingAuthorizer interface {
	authz.Authorizer

	// CallCount returns the number of recorded Authorized calls.
	CallCount() int
	// CallContexts returns the contexts received by the recorded Authorized calls.
	CallContexts() []context.Context
	// CallMethods returns the method names received by the recorded Authorized calls.
	CallMethods() []string
	// EnrichmentCallCount returns the number of recorded EnrichContext calls.
	EnrichmentCallCount() int
	// EnrichmentCallContexts returns the contexts received by the recorded EnrichContext calls.
	EnrichmentCallContexts() []context.Context
	// EnrichmentCallMethods returns the method names received by the recorded EnrichContext calls.
	EnrichmentCallMethods() []string
}

// recordingAuthorizer is the unexported implementation of RecordingAuthorizer.
type recordingAuthorizer struct {
	calls    int
	contexts []context.Context
	methods  []string

	enrichmentCalls    int
	enrichmentContexts []context.Context
	enrichmentMethods  []string

	err error
}

var _ RecordingAuthorizer = (*recordingAuthorizer)(nil)

// Authorized records the call and returns the preset error, or nil if none was set.
func (r *recordingAuthorizer) Authorized(ctx context.Context, method string) error {
	r.calls++
	r.contexts = append(r.contexts, ctx)
	r.methods = append(r.methods, method)
	return r.err
}

func (r *recordingAuthorizer) EnrichContext(ctx context.Context, method string) context.Context {
	r.enrichmentCalls++
	r.enrichmentContexts = append(r.enrichmentContexts, ctx)
	r.enrichmentMethods = append(r.enrichmentMethods, method)
	return ctx
}

// CallCount returns the number of recorded Authorized calls.
func (r *recordingAuthorizer) CallCount() int {
	return r.calls
}

// CallContexts returns the contexts received by the recorded Authorized calls.
func (r *recordingAuthorizer) CallContexts() []context.Context {
	return r.contexts
}

// CallMethods returns the method names received by the recorded Authorized calls.
func (r *recordingAuthorizer) CallMethods() []string {
	return r.methods
}

// EnrichmentCallCount returns the number of recorded EnrichContext calls.
func (r *recordingAuthorizer) EnrichmentCallCount() int {
	return r.enrichmentCalls
}

// EnrichmentCallContexts returns the contexts received by the recorded EnrichContext calls.
func (r *recordingAuthorizer) EnrichmentCallContexts() []context.Context {
	return r.enrichmentContexts
}

// EnrichmentCallMethods returns the method names received by the recorded EnrichContext calls.
func (r *recordingAuthorizer) EnrichmentCallMethods() []string {
	return r.enrichmentMethods
}

// NewRecordingAuthorizer returns a RecordingAuthorizer whose fields are all
// unset. The testing.TB parameter is ignored.
func NewRecordingAuthorizer(_ testing.TB) RecordingAuthorizer {
	return &recordingAuthorizer{}
}

// NewRejectingRecordingAuthorizer returns a RecordingAuthorizer that returns
// the given error from every Authorized call. The testing.TB parameter is
// ignored.
func NewRejectingRecordingAuthorizer(_ testing.TB, rejectingError error) RecordingAuthorizer {
	return &recordingAuthorizer{err: rejectingError}
}
