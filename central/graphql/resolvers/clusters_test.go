package resolvers

import (
	"context"
	"errors"
	"testing"

	namespaceMocks "github.com/stackrox/rox/central/namespace/datastore/mocks"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestIstioEnabled(t *testing.T) {
	istioSystemQuery := func() *v1.Query {
		return search.NewQueryBuilder().AddExactMatches(search.Namespace, "istio-system").ProtoQuery()
	}

	testCases := map[string]struct {
		count    int
		countErr error
		want     bool
		wantErr  bool
	}{
		"istio-system present": {count: 1, want: true},
		"istio-system absent":  {count: 0, want: false},
		"multiple matches":     {count: 3, want: true},
		"count failure":        {countErr: errors.New("deadline exceeded"), wantErr: true},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			namespaces := namespaceMocks.NewMockDataStore(ctrl)
			var gotQuery *v1.Query
			namespaces.EXPECT().Count(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, q *v1.Query) (int, error) {
					gotQuery = q
					return tc.count, tc.countErr
				})

			resolver := &clusterResolver{root: &Resolver{NamespaceDataStore: namespaces}}
			got, err := resolver.IstioEnabled(context.Background())

			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			protoassert.Equal(t, istioSystemQuery(), gotQuery, "IstioEnabled must count the istio-system exact-match query")
		})
	}
}
