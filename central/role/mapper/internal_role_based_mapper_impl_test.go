package mapper

import (
	"context"
	"testing"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/auth/tokens"
	"github.com/stackrox/rox/pkg/protoassert"
	"github.com/stretchr/testify/suite"
)

func TestInternalRoleBasedMapper(t *testing.T) {
	suite.Run(t, new(InternalRoleBasedMapperTestSuite))
}

type InternalRoleBasedMapperTestSuite struct {
	suite.Suite

	ctx    context.Context
	mapper permissions.RoleMapper
}

func (s *InternalRoleBasedMapperTestSuite) SetupTest() {
	s.ctx = context.Background()
	s.mapper = NewInternalRoleBasedMapper()
}

// serializeRole renders the given role into the JSON payload form expected
// inside the "internalRoles" user descriptor attribute.
func (s *InternalRoleBasedMapperTestSuite) serializeRole(role *tokens.InternalRole) string {
	serialized, err := role.MarshalJSON()
	s.Require().NoError(err, "serializing the internal role should have succeeded")
	return string(serialized)
}

func (s *InternalRoleBasedMapperTestSuite) TestNoInternalRolesAttributeResolvesNoRoles() {
	userDescriptors := map[string]*permissions.UserDescriptor{
		"no attributes at all": {
			UserID: "internal-user",
		},
		"only unrelated attributes": {
			UserID: "internal-user",
			Attributes: map[string][]string{
				"email": {"internal-user@domain.tld"},
			},
		},
		"empty internalRoles attribute": {
			UserID: "internal-user",
			Attributes: map[string][]string{
				"internalRoles": {},
			},
		},
	}

	for name, userDescriptor := range userDescriptors {
		s.Run(name, func() {
			roles, err := s.mapper.FromUserDescriptor(s.ctx, userDescriptor)
			s.Require().NoError(err, "mapping should have succeeded")
			s.NotNil(roles, "resolved roles should never be nil")
			s.Empty(roles, "no role should have been resolved")
		})
	}
}

func (s *InternalRoleBasedMapperTestSuite) TestSingleRoleIsResolved() {
	expectedRole := &tokens.InternalRole{
		RoleName: "internal-role",
		Permissions: map[storage.Access][]string{
			storage.Access_READ_ACCESS:       {"Alert", "Deployment"},
			storage.Access_READ_WRITE_ACCESS: {"Policy"},
		},
		Clusters: tokens.ClusterScopes{
			"cluster-id-1": {"*"},
			"cluster-id-2": {"namespace-1", "namespace-2"},
		},
	}
	userDescriptor := &permissions.UserDescriptor{
		UserID:     "internal-user",
		Attributes: map[string][]string{"internalRoles": {s.serializeRole(expectedRole)}},
	}

	roles, err := s.mapper.FromUserDescriptor(s.ctx, userDescriptor)
	s.Require().NoError(err, "mapping should have succeeded")

	s.Require().Len(roles, 1, "exactly one role should have been resolved")
	resolvedRole := roles[0]
	s.Equal(expectedRole.GetRoleName(), resolvedRole.GetRoleName(), "role name should match the serialized role")
	s.Equal(expectedRole.GetPermissions(), resolvedRole.GetPermissions(), "permissions should match the serialized role")
	protoassert.Equal(s.T(), expectedRole.GetAccessScope(), resolvedRole.GetAccessScope(), "access scope should match the serialized role")
}

func (s *InternalRoleBasedMapperTestSuite) TestMultipleRolesAreResolvedInOrder() {
	expectedRoles := []*tokens.InternalRole{
		{
			RoleName: "first-role",
			Permissions: map[storage.Access][]string{
				storage.Access_READ_ACCESS: {"Alert"},
			},
			Clusters: tokens.ClusterScopes{"cluster-id-1": {"*"}},
		},
		{
			RoleName: "second-role",
			Permissions: map[storage.Access][]string{
				storage.Access_READ_WRITE_ACCESS: {"Deployment"},
			},
			Clusters: tokens.ClusterScopes{"cluster-id-2": {"stackrox"}},
		},
	}
	serializedRoles := make([]string, 0, len(expectedRoles))
	for _, role := range expectedRoles {
		serializedRoles = append(serializedRoles, s.serializeRole(role))
	}
	userDescriptor := &permissions.UserDescriptor{
		UserID:     "internal-user",
		Attributes: map[string][]string{"internalRoles": serializedRoles},
	}

	roles, err := s.mapper.FromUserDescriptor(s.ctx, userDescriptor)
	s.Require().NoError(err, "mapping should have succeeded")

	s.Require().Len(roles, len(expectedRoles), "all roles should have been resolved")
	for i, expectedRole := range expectedRoles {
		s.Equal(expectedRole.GetRoleName(), roles[i].GetRoleName(), "role at position %d should match the serialized role", i)
	}
}

func (s *InternalRoleBasedMapperTestSuite) TestInvalidPayloadCausesError() {
	invalidPayloads := map[string]string{
		"empty payload":    "",
		"malformed JSON":   "{invalid",
		"unexpected shape": `["role"]`,
	}

	for name, payload := range invalidPayloads {
		s.Run(name, func() {
			userDescriptor := &permissions.UserDescriptor{
				UserID:     "internal-user",
				Attributes: map[string][]string{"internalRoles": {payload}},
			}

			roles, err := s.mapper.FromUserDescriptor(s.ctx, userDescriptor)
			s.Error(err, "mapping should have failed")
			s.ErrorContains(err, "unmarshaling internal role", "the unmarshaling failure should be wrapped")
			s.Nil(roles, "no roles should be returned on error")
		})
	}
}
