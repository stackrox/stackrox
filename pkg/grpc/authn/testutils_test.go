package authn

import (
	"context"

	"github.com/stackrox/rox/pkg/grpc/requestinfo"
)

// fakeExtractor is a test stand-in for IdentityExtractor with canned results
// that also records how often it was consulted.
type fakeExtractor struct {
	identity Identity
	err      *ExtractorError
	calls    int
}

func (f *fakeExtractor) IdentityForRequest(_ context.Context, _ requestinfo.RequestInfo) (Identity, *ExtractorError) {
	f.calls++
	return f.identity, f.err
}

var _ IdentityExtractor = (*fakeExtractor)(nil)
