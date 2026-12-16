package service

import (
	"testing"

	deploymentMocks "github.com/stackrox/rox/central/deployment/datastore/mocks"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/pkg/search"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestListDeploymentsSort(t *testing.T) {
	id := search.DeploymentID.String()
	name := search.DeploymentName.String()
	namespace := search.Namespace.String()
	cases := map[string]struct {
		sort     *v1.SortOption
		sorts    []*v1.SortOption
		expected []*v1.QuerySortOption
	}{
		"deployment name": {
			sort:     &v1.SortOption{Field: name},
			expected: []*v1.QuerySortOption{{Field: name}, {Field: id}},
		},
		"namespace descending": {
			sort:     &v1.SortOption{Field: namespace, Reversed: true},
			expected: []*v1.QuerySortOption{{Field: namespace, Reversed: true}, {Field: id}},
		},
		"multiple fields": {
			sorts:    []*v1.SortOption{{Field: namespace}, {Field: name}},
			expected: []*v1.QuerySortOption{{Field: namespace}, {Field: name}, {Field: id}},
		},
		"explicit deployment ID descending": {
			sorts:    []*v1.SortOption{{Field: namespace}, {Field: id, Reversed: true}},
			expected: []*v1.QuerySortOption{{Field: namespace}, {Field: id, Reversed: true}, {Field: id}},
		},
		"no requested sort": {
			expected: []*v1.QuerySortOption{{Field: id}},
		},
	}

	for desc, tc := range cases {
		t.Run(desc, func(t *testing.T) {
			ctx := t.Context()
			ds := deploymentMocks.NewMockDataStore(gomock.NewController(t))
			svc := &serviceImpl{datastore: ds}

			req := &v1.RawQuery{
				Query: `Image ID:"c41b1d86-4d38-5f6b-b130-7842be0f65ce"`,
				Pagination: &v1.Pagination{
					SortOption: tc.sort, SortOptions: tc.sorts, Limit: 10, Offset: 10,
				},
			}
			expected, err := search.ParseQuery(req.GetQuery())
			require.NoError(t, err)
			expected.Pagination = &v1.QueryPagination{SortOptions: tc.expected, Limit: 10, Offset: 10}
			ds.EXPECT().SearchListDeployments(ctx, expected).Return(nil, nil)

			_, err = svc.ListDeployments(ctx, req)
			require.NoError(t, err)
		})
	}
}
