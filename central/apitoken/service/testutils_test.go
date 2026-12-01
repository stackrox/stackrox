package service

import (
	"github.com/stackrox/rox/central/role"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/defaults/accesscontrol"
	"github.com/stackrox/rox/pkg/grpc/authn/mocks"
	"github.com/stackrox/rox/pkg/testutils/roletest"
	"go.uber.org/mock/gomock"
)

var (
	readRole = roletest.NewResolvedRole("Analyst",
		map[string]storage.Access{
			"Image":      storage.Access_READ_ACCESS,
			"Deployment": storage.Access_READ_ACCESS,
		},
		role.AccessScopeIncludeAll,
	)
	writeRole = roletest.NewResolvedRole("Admin",
		map[string]storage.Access{
			"Image":      storage.Access_READ_WRITE_ACCESS,
			"Deployment": storage.Access_READ_WRITE_ACCESS,
		},
		role.AccessScopeIncludeAll,
	)
	noneRole = roletest.NewResolvedRole(accesscontrol.None,
		map[string]storage.Access{},
		role.AccessScopeIncludeAll,
	)
)

// newMockIdentity returns a mock identity with the given roles that can be
// passed through authn.ContextWithIdentity. The methods required for token
// creation logging are stubbed out as well.
func newMockIdentity(ctrl *gomock.Controller, roles ...permissions.ResolvedRole) *mocks.MockIdentity {
	mockIdentity := mocks.NewMockIdentity(ctrl)
	mockIdentity.EXPECT().Roles().Return(roles).AnyTimes()
	mockIdentity.EXPECT().UID().Return("sso:0000-0000:admin").AnyTimes()
	mockIdentity.EXPECT().ExternalAuthProvider().Return(nil).AnyTimes()
	return mockIdentity
}
