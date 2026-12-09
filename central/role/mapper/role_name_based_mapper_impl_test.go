package mapper

import (
	"context"
	"testing"

	"github.com/pkg/errors"
	roleMocks "github.com/stackrox/rox/central/role/datastore/mocks"
	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/auth/permissions/utils"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/testutils/roletest"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"
)

func TestRoleNameBasedMapper(t *testing.T) {
	suite.Run(t, new(RoleNameBasedMapperTestSuite))
}

type RoleNameBasedMapperTestSuite struct {
	suite.Suite

	ctx context.Context

	mockCtrl *gomock.Controller

	mockRoles *roleMocks.MockDataStore

	mapper permissions.RoleMapper
}

func (s *RoleNameBasedMapperTestSuite) SetupTest() {
	s.ctx = context.Background()

	s.mockCtrl = gomock.NewController(s.T())

	s.mockRoles = roleMocks.NewMockDataStore(s.mockCtrl)

	s.mapper = NewRoleBasedMapper(s.mockRoles)
}

func (s *RoleNameBasedMapperTestSuite) TearDownTest() {
	s.mockCtrl.Finish()
}

func (s *RoleNameBasedMapperTestSuite) TestNoRoleAttributeResolvesNoRoles() {
	userDescriptors := map[string]*permissions.UserDescriptor{
		"no attributes at all": {
			UserID: "testuserid",
		},
		"only unrelated attributes": {
			UserID: "testuserid",
			Attributes: map[string][]string{
				"email": {"testuser@domain.tld"},
			},
		},
		"empty role attribute": {
			UserID:     "testuserid",
			Attributes: map[string][]string{"role": {}},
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

func (s *RoleNameBasedMapperTestSuite) TestSingleRoleIsResolved() {
	expectedResolvedRole := roletest.NewResolvedRoleWithDenyAll(
		"TeamAwesome",
		utils.FromResourcesWithAccess(resources.AllResourcesViewPermissions()...))
	s.mockRoles.
		EXPECT().
		GetAndResolveRole(s.ctx, "TeamAwesome").
		Times(1).
		Return(expectedResolvedRole, nil)

	userDescriptor := &permissions.UserDescriptor{
		UserID:     "coolguysid",
		Attributes: map[string][]string{"role": {"TeamAwesome"}},
	}

	roles, err := s.mapper.FromUserDescriptor(s.ctx, userDescriptor)
	s.Require().NoError(err, "mapping should have succeeded")
	s.ElementsMatch([]permissions.ResolvedRole{expectedResolvedRole}, roles, "since a single role was given, that role should be returned")
}

func (s *RoleNameBasedMapperTestSuite) TestMultipleRolesAreResolved() {
	expectedResolvedRole1 := roletest.NewResolvedRoleWithDenyAll(
		"TeamAwesome",
		utils.FromResourcesWithAccess(resources.AllResourcesViewPermissions()...))
	expectedResolvedRole2 := roletest.NewResolvedRoleWithDenyAll(
		"TeamEvenAwesomer",
		utils.FromResourcesWithAccess(resources.AllResourcesModifyPermissions()...))
	s.mockRoles.
		EXPECT().
		GetAndResolveRole(s.ctx, "TeamAwesome").
		Times(1).
		Return(expectedResolvedRole1, nil)
	s.mockRoles.
		EXPECT().
		GetAndResolveRole(s.ctx, "TeamEvenAwesomer").
		Times(1).
		Return(expectedResolvedRole2, nil)

	userDescriptor := &permissions.UserDescriptor{
		UserID:     "coolguysid",
		Attributes: map[string][]string{"role": {"TeamAwesome", "TeamEvenAwesomer"}},
	}

	roles, err := s.mapper.FromUserDescriptor(s.ctx, userDescriptor)
	s.Require().NoError(err, "mapping should have succeeded")
	s.ElementsMatch([]permissions.ResolvedRole{expectedResolvedRole1, expectedResolvedRole2}, roles, "expected both roles to be present")
}

func (s *RoleNameBasedMapperTestSuite) TestOnlyNoneRoleIsFilteredOut() {
	expectedNoneRole := roletest.NewResolvedRoleWithDenyAll(
		"None",
		utils.FromResourcesWithAccess(resources.AllResourcesViewPermissions()...))
	s.mockRoles.
		EXPECT().
		GetAndResolveRole(s.ctx, "None").
		Times(1).
		Return(expectedNoneRole, nil)

	userDescriptor := &permissions.UserDescriptor{
		UserID:     "testuserid",
		Attributes: map[string][]string{"role": {"None"}},
	}

	roles, err := s.mapper.FromUserDescriptor(s.ctx, userDescriptor)
	s.Require().NoError(err, "mapping should have succeeded")
	s.NotNil(roles, "resolved roles should never be nil")
	s.Empty(roles, "since only the None role was given, no role should be returned")
}

func (s *RoleNameBasedMapperTestSuite) TestNoneRoleIsFilteredOutAmongOthers() {
	expectedResolvedRole := roletest.NewResolvedRoleWithDenyAll(
		"TeamAwesome",
		utils.FromResourcesWithAccess(resources.AllResourcesViewPermissions()...))
	expectedNoneRole := roletest.NewResolvedRoleWithDenyAll(
		"None",
		utils.FromResourcesWithAccess(resources.AllResourcesViewPermissions()...))
	s.mockRoles.
		EXPECT().
		GetAndResolveRole(s.ctx, "TeamAwesome").
		Times(1).
		Return(expectedResolvedRole, nil)
	s.mockRoles.
		EXPECT().
		GetAndResolveRole(s.ctx, "None").
		Times(1).
		Return(expectedNoneRole, nil)

	userDescriptor := &permissions.UserDescriptor{
		UserID:     "coolguysid",
		Attributes: map[string][]string{"role": {"TeamAwesome", "None"}},
	}

	roles, err := s.mapper.FromUserDescriptor(s.ctx, userDescriptor)
	s.Require().NoError(err, "mapping should have succeeded")
	s.ElementsMatch([]permissions.ResolvedRole{expectedResolvedRole}, roles, "expected None role to be filtered out and the other one to be present")
}

func (s *RoleNameBasedMapperTestSuite) TestUnknownRoleNameIsIgnored() {
	// A role name that does not correspond to an existing role is resolved
	// to nil without an error and should hence be silently ignored.
	s.mockRoles.
		EXPECT().
		GetAndResolveRole(s.ctx, "NonexistentRole").
		Times(1).
		Return(nil, nil)

	userDescriptor := &permissions.UserDescriptor{
		UserID:     "coolguysid",
		Attributes: map[string][]string{"role": {"NonexistentRole"}},
	}

	roles, err := s.mapper.FromUserDescriptor(s.ctx, userDescriptor)
	s.Require().NoError(err, "mapping should have succeeded")
	s.NotNil(roles, "resolved roles should never be nil")
	s.Empty(roles, "since the only given role does not exist, no role should be returned")
}

func (s *RoleNameBasedMapperTestSuite) TestRoleFetchFailureCausesError() {
	s.mockRoles.
		EXPECT().
		GetAndResolveRole(s.ctx, "TeamAwesome").
		Times(1).
		Return(nil, errors.New("error should be returned"))

	userDescriptor := &permissions.UserDescriptor{
		UserID:     "coolguysid",
		Attributes: map[string][]string{"role": {"TeamAwesome"}},
	}

	roles, err := s.mapper.FromUserDescriptor(s.ctx, userDescriptor)
	s.Error(err, "mapping should have failed")
	s.ErrorContains(err, "loading role", "the store failure should be wrapped")
	s.Nil(roles, "no roles should be returned on error")
}
