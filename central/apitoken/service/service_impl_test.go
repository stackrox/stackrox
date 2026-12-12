package service

import (
	"testing"

	backendMock "github.com/stackrox/rox/central/apitoken/backend/mocks"
	"github.com/stackrox/rox/central/role"
	roleMock "github.com/stackrox/rox/central/role/datastore/mocks"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/grpc/authn"
	"github.com/stackrox/rox/pkg/grpc/authn/mocks"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stackrox/rox/pkg/testutils/roletest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var (
	acmAccessControlDelegationEnabledCases = map[string]bool{
		"ACM Access control delegation enabled":  true,
		"ACM Access control delegation disabled": false,
	}
)

func TestServiceImpl_ListAllowedRoles_SortsRoleAlphabetically(t *testing.T) {
	roleOne := roletest.NewResolvedRole("Writer", map[string]storage.Access{},
		role.AccessScopeIncludeAll,
	)

	roleTwo := roletest.NewResolvedRole("Admin", map[string]storage.Access{},
		role.AccessScopeIncludeAll,
	)

	roleThree := roletest.NewResolvedRole("Analyst", map[string]storage.Access{},
		role.AccessScopeIncludeAll,
	)
	testResolvedRoles := []permissions.ResolvedRole{roleOne, roleTwo, roleThree}

	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	mockIdentity := mocks.NewMockIdentity(mockCtrl)
	mockIdentity.EXPECT().Roles().Return(testResolvedRoles).AnyTimes()

	mockDatastore := roleMock.NewMockDataStore(mockCtrl)
	mockDatastore.EXPECT().
		GetAllResolvedRoles(gomock.Any()).
		Return(testResolvedRoles, nil).
		Times(2) // Once for the ACM feature flag disabled and once enabled

	s := &serviceImpl{roles: mockDatastore}

	for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
		t.Run(name, func(it *testing.T) {
			ctx := it.Context()
			if acmAccessControlDelegationEnabled {
				it.Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
				ctx = permissions.ContextWithResolvedRoles(ctx, testResolvedRoles)
			} else {
				ctx = authn.ContextWithIdentity(ctx, mockIdentity, t)
			}
			actual, err := s.ListAllowedTokenRoles(ctx, &v1.Empty{})

			require.NoError(t, err)

			expected := []string{"Admin", "Analyst", "Writer"}
			assert.Equal(t, expected, actual.GetRoleNames())
		})
	}
}

func TestServiceImpl_GenerateToken_RejectsInvalidRequests(t *testing.T) {
	testCases := map[string]struct {
		req           *v1.GenerateTokenRequest
		userRoles     []permissions.ResolvedRole
		prepareDS     func(ds *roleMock.MockDataStore)
		expectedError error
	}{
		"token name cannot be empty": {
			req:           &v1.GenerateTokenRequest{},
			expectedError: errox.InvalidArgs,
		},
		"must use either role or roles, but not both": {
			req: &v1.GenerateTokenRequest{
				Name:  "test-token",
				Role:  "Analyst",
				Roles: []string{"Analyst"},
			},
			expectedError: errox.InvalidArgs,
		},
		"requested role does not exist": {
			req: &v1.GenerateTokenRequest{
				Name: "test-token",
				Role: "DoesNotExist",
			},
			prepareDS: func(ds *roleMock.MockDataStore) {
				ds.EXPECT().GetAndResolveRole(gomock.Any(), "DoesNotExist").Return(nil, nil)
			},
			expectedError: errox.InvalidArgs,
		},
		"role retrieval fails": {
			req: &v1.GenerateTokenRequest{
				Name: "test-token",
				Role: "Analyst",
			},
			prepareDS: func(ds *roleMock.MockDataStore) {
				ds.EXPECT().GetAndResolveRole(gomock.Any(), "Analyst").Return(nil, assert.AnError)
			},
			expectedError: assert.AnError,
		},
		"privilege escalation is rejected": {
			req: &v1.GenerateTokenRequest{
				Name: "test-token",
				Role: "Admin",
			},
			userRoles: []permissions.ResolvedRole{readRole},
			prepareDS: func(ds *roleMock.MockDataStore) {
				ds.EXPECT().GetAndResolveRole(gomock.Any(), "Admin").Return(writeRole, nil)
			},
			expectedError: errox.NotAuthorized,
		},
		"no identity in context": {
			req: &v1.GenerateTokenRequest{
				Name: "test-token",
				Role: "Analyst",
			},
			prepareDS: func(ds *roleMock.MockDataStore) {
				ds.EXPECT().GetAndResolveRole(gomock.Any(), "Analyst").Return(readRole, nil)
			},
			expectedError: errox.NoCredentials,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(it *testing.T) {
			for activation, enabled := range acmAccessControlDelegationEnabledCases {
				it.Run(activation, func(iit *testing.T) {
					if enabled {
						iit.Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
					}
					mockCtrl := gomock.NewController(iit)
					defer mockCtrl.Finish()

					mockDatastore := roleMock.NewMockDataStore(mockCtrl)
					if tc.prepareDS != nil {
						tc.prepareDS(mockDatastore)
					}

					s := &serviceImpl{
						backend: backendMock.NewMockBackend(mockCtrl),
						roles:   mockDatastore,
					}

					ctx := iit.Context()
					// The "no identity in context" case deliberately keeps a plain context.
					if name != "no identity in context" {
						if enabled {
							// GenerateToken relies on the identity to log the token creation.
							// The roles are retrieved from the context, and not from the identity.
							ctx = authn.ContextWithIdentity(ctx, newMockIdentity(mockCtrl, nil), iit)
							ctx = permissions.ContextWithResolvedRoles(ctx, tc.userRoles)
						} else {
							ctx = authn.ContextWithIdentity(ctx, newMockIdentity(mockCtrl, tc.userRoles...), iit)
						}
					}

					resp, err := s.GenerateToken(ctx, tc.req)
					require.Error(iit, err)
					assert.Nil(iit, resp)
					require.ErrorIs(iit, err, tc.expectedError)
				})
			}
		})
	}
}

func TestServiceImpl_GenerateToken_IssuesToken(t *testing.T) {
	expiration := timestamppb.Now()

	expectedMetadata := &storage.TokenMetadata{
		Id:    "metadata-id",
		Name:  "test-token",
		Roles: []string{"Analyst"},
	}

	testCases := map[string]struct {
		req       *v1.GenerateTokenRequest
		prepareDS func(ds *roleMock.MockDataStore)
	}{
		"single role field is converted to roles": {
			req: &v1.GenerateTokenRequest{
				Name: "test-token",
				Role: "Analyst",
			},
			prepareDS: func(ds *roleMock.MockDataStore) {
				ds.EXPECT().GetAndResolveRole(gomock.Any(), "Analyst").Return(readRole, nil)
			},
		},
		"multiple roles": {
			req: &v1.GenerateTokenRequest{
				Name:  "test-token",
				Roles: []string{"Analyst", "Admin"},
			},
			prepareDS: func(ds *roleMock.MockDataStore) {
				ds.EXPECT().GetAndResolveRole(gomock.Any(), "Analyst").Return(readRole, nil)
				ds.EXPECT().GetAndResolveRole(gomock.Any(), "Admin").Return(writeRole, nil)
			},
		},
		"with expiration": {
			req: &v1.GenerateTokenRequest{
				Name:       "test-token",
				Role:       "Analyst",
				Expiration: expiration,
			},
			prepareDS: func(ds *roleMock.MockDataStore) {
				ds.EXPECT().GetAndResolveRole(gomock.Any(), "Analyst").Return(readRole, nil)
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(it *testing.T) {
			for subCaseName, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
				it.Run(subCaseName, func(iit *testing.T) {
					if acmAccessControlDelegationEnabled {
						iit.Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
					}
					mockCtrl := gomock.NewController(iit)
					defer mockCtrl.Finish()

					mockDatastore := roleMock.NewMockDataStore(mockCtrl)
					tc.prepareDS(mockDatastore)

					expectedRoleNames := []string{"Analyst"}
					if name == "multiple roles" {
						expectedRoleNames = []string{"Analyst", "Admin"}
					}
					// The user holds the Admin role, hence requesting any subset of its
					// permissions must not be considered a privilege escalation.
					mockBackend := backendMock.NewMockBackend(mockCtrl)
					mockBackend.EXPECT().IssueRoleToken(gomock.Any(), "test-token", expectedRoleNames, gomock.Any()).
						Return("issued-token", expectedMetadata, nil)

					s := &serviceImpl{
						backend: mockBackend,
						roles:   mockDatastore,
					}

					ctx := iit.Context()
					if acmAccessControlDelegationEnabled {
						ctx = authn.ContextWithIdentity(ctx, newMockIdentity(mockCtrl, nil), iit)
						ctx = permissions.ContextWithResolvedRoles(ctx, []permissions.ResolvedRole{writeRole})
					} else {
						ctx = authn.ContextWithIdentity(ctx, newMockIdentity(mockCtrl, writeRole), iit)
					}

					resp, err := s.GenerateToken(ctx, tc.req)

					require.NoError(iit, err)
					require.NotNil(iit, resp)
					assert.Equal(iit, "issued-token", resp.GetToken())
					protoassert.Equal(iit, expectedMetadata, resp.GetMetadata())
				})
			}
		})
	}
}

func TestServiceImpl_ListAllowedTokenRoles_FiltersUnassignableRoles(t *testing.T) {
	for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
		t.Run(name, func(it *testing.T) {
			if acmAccessControlDelegationEnabled {
				it.Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
			}
			mockCtrl := gomock.NewController(it)
			defer mockCtrl.Finish()

			mockDatastore := roleMock.NewMockDataStore(mockCtrl)
			mockDatastore.EXPECT().
				GetAllResolvedRoles(gomock.Any()).
				Return([]permissions.ResolvedRole{writeRole, noneRole, readRole}, nil)

			s := &serviceImpl{roles: mockDatastore}

			ctx := it.Context()
			if acmAccessControlDelegationEnabled {
				ctx = authn.ContextWithIdentity(ctx, newMockIdentity(mockCtrl), it)
				ctx = permissions.ContextWithResolvedRoles(ctx, []permissions.ResolvedRole{readRole})
			} else {
				ctx = authn.ContextWithIdentity(ctx, newMockIdentity(mockCtrl, readRole), it)
			}

			actual, err := s.ListAllowedTokenRoles(ctx, &v1.Empty{})

			require.NoError(it, err)
			// "None" is never assignable and "Admin" would be a privilege escalation
			// for a user that only holds the "Analyst" role.
			assert.Equal(it, []string{"Analyst"}, actual.GetRoleNames())
		})
	}
}

func TestServiceImpl_ListAllowedTokenRoles_ErrorCases(t *testing.T) {
	testCases := map[string]struct {
		acmAccessControlDelegationEnabled bool

		prepareDS     func(ds *roleMock.MockDataStore)
		withID        bool
		expectedError error
	}{
		"role retrieval fails": {
			prepareDS: func(ds *roleMock.MockDataStore) {
				ds.EXPECT().
					GetAllResolvedRoles(gomock.Any()).
					Return(nil, assert.AnError)
			},
			withID:        true,
			expectedError: assert.AnError,
		},
		"no identity in context": {
			withID:        false,
			expectedError: errox.NoCredentials,
		},
		"[ACM access control delegation] role retrieval fails": {
			acmAccessControlDelegationEnabled: true,

			prepareDS: func(ds *roleMock.MockDataStore) {
				ds.EXPECT().
					GetAllResolvedRoles(gomock.Any()).
					Return(nil, assert.AnError)
			},
			withID:        true,
			expectedError: assert.AnError,
		},
		// Note: with ACM access control delegation enabled,
		// roles are fetched directly from the context. The
		// absence of identity in the context is not an issue anymore.
	}

	for name, tc := range testCases {
		t.Run(name, func(it *testing.T) {
			if tc.acmAccessControlDelegationEnabled {
				it.Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
			}
			mockCtrl := gomock.NewController(it)
			defer mockCtrl.Finish()

			mockDatastore := roleMock.NewMockDataStore(mockCtrl)
			if tc.prepareDS != nil {
				tc.prepareDS(mockDatastore)
			}

			s := &serviceImpl{roles: mockDatastore}

			ctx := it.Context()
			if tc.withID {
				ctx = authn.ContextWithIdentity(ctx, newMockIdentity(mockCtrl), it)
			}

			resp, err := s.ListAllowedTokenRoles(ctx, &v1.Empty{})

			require.ErrorIs(it, err, tc.expectedError)
			assert.Nil(it, resp)
		})
	}
}
