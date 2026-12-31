package observe

import (
	"testing"

	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/auth/permissions/mocks"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/grpc/authn"
	authnMocks "github.com/stackrox/rox/pkg/grpc/authn/mocks"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"
)

var (
	acmAccessControlDelegationEnabledCases = map[string]bool{
		"ACM Access control delegation enabled":  true,
		"ACM Access control delegation disabled": false,
	}
)

func TestUtils(t *testing.T) {
	suite.Run(t, new(utilsTestSuite))
}

type utilsTestSuite struct {
	suite.Suite
}

func (s *utilsTestSuite) TestCalculateUser() {
	for name, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
		s.Run(name, func() {
			if acmAccessControlDelegationEnabled {
				s.T().Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
			}
			ctx := s.T().Context()

			s.Run("without identity in context", func() {
				s.Nil(calculateUser(ctx), "user should be nil if context has no identity")
			})

			s.Run("with identity in context", func() {
				ctrl := gomock.NewController(s.T())

				accessScope := &storage.SimpleAccessScope{
					Name: "scope-name",
					Rules: &storage.SimpleAccessScope_Rules{
						IncludedNamespaces: []*storage.SimpleAccessScope_Rules_Namespace{
							{ClusterName: "cluster-name", NamespaceName: "namespace"},
						},
					},
				}

				role := mocks.NewMockResolvedRole(ctrl)
				role.EXPECT().GetRoleName().Return("Admin")
				role.EXPECT().GetPermissions().Return(map[string]storage.Access{
					"Alarm": storage.Access_READ_WRITE_ACCESS,
				})
				// GetAccessScope() is called both for the scope name and the scope rules.
				role.EXPECT().GetAccessScope().Return(accessScope).Times(2)

				identity := authnMocks.NewMockIdentity(ctrl)
				// User() is called both for the username and the friendly name,
				// Roles() both for the slice capacity and the iteration.
				identity.EXPECT().User().Return(&storage.UserInfo{
					Username:     "user-name",
					FriendlyName: "friendly-name",
				}).Times(2)
				identity.EXPECT().Permissions().Return(map[string]storage.Access{
					"Alarm": storage.Access_READ_WRITE_ACCESS,
				}).AnyTimes()
				identity.EXPECT().Roles().Return([]permissions.ResolvedRole{role}).Times(1)

				ctxWithIdentity := authn.ContextWithIdentity(ctx, identity, s.T())
				if acmAccessControlDelegationEnabled {
					ctxWithIdentity = permissions.ContextWithResolvedRoles(ctxWithIdentity, identity.Roles())
				}
				user := calculateUser(ctxWithIdentity)

				s.Require().NotNil(user)
				protoassert.Equal(s.T(), &v1.AuthorizationTraceResponse_User{
					Username:     "user-name",
					FriendlyName: "friendly-name",
					AggregatedPermissions: map[string]storage.Access{
						"Alarm": storage.Access_READ_WRITE_ACCESS,
					},
					Roles: []*v1.AuthorizationTraceResponse_User_Role{
						{
							Name: "Admin",
							Permissions: map[string]storage.Access{
								"Alarm": storage.Access_READ_WRITE_ACCESS,
							},
							AccessScopeName: "scope-name",
							AccessScope:     accessScope.GetRules(),
						},
					},
				}, user)
			})
		})
	}
}
