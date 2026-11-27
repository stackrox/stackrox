package service

import (
	"context"
	"fmt"
	"slices"

	roleValidation "github.com/stackrox/rox/central/role"
	roleDS "github.com/stackrox/rox/central/role/datastore"
	v1 "github.com/stackrox/rox/generated/internalapi/central/v1"
	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/tokens"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/sac/resources"
)

const (
	internalRoleName = "internal role"
)

var accessReadChecker = sac.AllowFixedScopes(
	sac.AccessModeScopeKeys(storage.Access_READ_ACCESS),
	sac.ResourceScopeKeys(resources.Access),
)

func validatePermissionSetConstrains(ps *storage.PermissionSet) error {
	if ps.GetAccessConstraint() != storage.AccessConstraint_ACCESS_CONSTRAINT_READ {
		return fmt.Errorf("permission set %q must constrain access to read", ps.GetName())
	}
	if ps.GetScopeConstraint() != storage.ScopeConstraint_SCOPE_CONSTRAINT_CLUSTER_NAMESPACE {
		return fmt.Errorf("permission set %q must constrain resources to cluster/namespace scope", ps.GetName())
	}
	return nil
}

// validateScopedReadOnlyPermissionSet ensures a permission set selected for a
// Sensor proxy token constrains access to read, resources to cluster/namespace,
// and holds only grants compatible with those constraints.
func validateScopedReadOnlyPermissionSet(ps *storage.PermissionSet) error {
	if err := validatePermissionSetConstrains(ps); err != nil {
		return err
	}
	return roleValidation.ValidatePermissionSet(ps)
}

type roleManager struct {
	roleStore roleDS.DataStore
}

// createRolesForRoxClaims builds one internal role per selected permission set,
// carrying each selection's HTTP request restrictions. Legacy permission
// requests and authentication-only requests yield a single role.
func (rm *roleManager) createRolesForRoxClaims(
	ctx context.Context,
	req *v1.GenerateTokenForPermissionsAndScopeRequest,
) ([]*tokens.InternalRole, error) {
	selectedSets := req.GetPermissionSets()
	if len(selectedSets) == 0 {
		return []*tokens.InternalRole{legacyRoleForRoxClaims(req.GetPermissions(), req.GetClusterScopes())}, nil
	}
	// Resolving the selected sets reads RBAC objects that the calling Sensor
	// identity may not access by itself. The derived context stays local to
	// this function and never widens the permissions granted by the issued roles.
	ctx = sac.WithGlobalAccessScopeChecker(ctx, accessReadChecker)
	permissionSets, err := rm.resolvePermissionSets(ctx, selectedSets)
	if err != nil {
		return nil, err
	}
	roles := make([]*tokens.InternalRole, 0, len(selectedSets))
	seen := make(map[string]struct{}, len(selectedSets))
	for i, permissionSet := range permissionSets {
		selected := selectedSets[i]
		if _, exists := seen[permissionSet.GetId()]; exists {
			return nil, errox.InvalidArgs.Newf("permission set %q is selected more than once", permissionSet.GetName())
		}
		seen[permissionSet.GetId()] = struct{}{}
		if err := validateScopedReadOnlyPermissionSet(permissionSet); err != nil {
			return nil, errox.InvalidArgs.CausedBy(err)
		}
		scopes, err := tokens.HTTPRequestScopesFromProto(selected.GetHttpRequestScopes())
		if err != nil {
			return nil, errox.InvalidArgs.CausedBy(err)
		}
		role := newInternalRole(req.GetClusterScopes())
		role.Permissions = make(map[storage.Access][]string, len(permissionSet.GetResourceToAccess()))
		for resource, access := range permissionSet.GetResourceToAccess() {
			role.Permissions[access] = append(role.Permissions[access], resource)
		}
		sortPermissions(role.Permissions)
		role.HTTPRequestScopes = scopes
		roles = append(roles, role)
	}
	return roles, nil
}

// legacyRoleForRoxClaims builds the single role for the legacy permission map
// form, or an authentication-only role when no permissions are requested.
// Every Sensor release with the proxy token flow, 4.10 through 5.0, requests
// the legacy form; permission set selection first ships with 5.1. Remove the
// legacy form once those Sensors are out of support.
func legacyRoleForRoxClaims(requestedPermissions map[string]v1.Access, clusterScopes []*v1.ClusterScope) *tokens.InternalRole {
	role := newInternalRole(clusterScopes)
	if len(requestedPermissions) > 0 {
		role.Permissions = make(map[storage.Access][]string, len(requestedPermissions))
		for resource, access := range requestedPermissions {
			level := convertAccess(access)
			role.Permissions[level] = append(role.Permissions[level], resource)
		}
		sortPermissions(role.Permissions)
	}
	return role
}

// newInternalRole creates an internal role carrying the requested cluster
// scopes and no resource permissions yet.
func newInternalRole(clusterScopes []*v1.ClusterScope) *tokens.InternalRole {
	role := &tokens.InternalRole{
		RoleName: internalRoleName,
	}
	if len(clusterScopes) > 0 {
		role.Clusters = make(tokens.ClusterScopes)
	}
	for _, requestedScope := range clusterScopes {
		clusterID := requestedScope.GetClusterId()
		if requestedScope.GetFullClusterAccess() {
			role.Clusters[clusterID] = []string{"*"}
			continue
		}
		role.Clusters[clusterID] = append(role.Clusters[clusterID], requestedScope.GetNamespaces()...)
	}
	return role
}

func sortPermissions(permissions map[storage.Access][]string) {
	for _, resources := range permissions {
		slices.Sort(resources)
	}
}

// resolvePermissionSets resolves every selector to its stored permission set,
// returning one set per selector in selection order. Name selectors share a
// single role store walk instead of walking once per selector; ID selectors
// are fetched directly.
func (rm *roleManager) resolvePermissionSets(ctx context.Context, selectedSets []*v1.PermissionSetSelection) ([]*storage.PermissionSet, error) {
	if rm.roleStore == nil {
		return nil, errox.ServerError.New("Sensor proxy permission set store unavailable")
	}
	names := make(map[string]struct{}, len(selectedSets))
	for _, selected := range selectedSets {
		if selected.GetId() == "" {
			names[selected.GetName()] = struct{}{}
		}
	}
	byName := make(map[string][]*storage.PermissionSet, len(names))
	if len(names) > 0 {
		matches, err := rm.roleStore.GetPermissionSetsFiltered(ctx, func(ps *storage.PermissionSet) bool {
			_, ok := names[ps.GetName()]
			return ps != nil && ok
		})
		if err != nil {
			return nil, err
		}
		for _, match := range matches {
			if match != nil {
				byName[match.GetName()] = append(byName[match.GetName()], match)
			}
		}
	}
	resolved := make([]*storage.PermissionSet, 0, len(selectedSets))
	for _, selected := range selectedSets {
		if id := selected.GetId(); id != "" {
			permissionSet, found, err := rm.roleStore.GetPermissionSet(ctx, id)
			if err != nil {
				return nil, err
			}
			if !found || permissionSet == nil {
				return nil, errox.NotFound.Newf("Sensor proxy permission set ID %q not found", id)
			}
			resolved = append(resolved, permissionSet)
			continue
		}
		name := selected.GetName()
		matches := byName[name]
		if len(matches) != 1 {
			return nil, errox.NotFound.Newf("Sensor proxy permission set %q did not resolve uniquely", name)
		}
		resolved = append(resolved, matches[0])
	}
	return resolved, nil
}

func convertAccess(access v1.Access) storage.Access {
	switch access {
	case v1.Access_READ_ACCESS:
		return storage.Access_READ_ACCESS
	case v1.Access_READ_WRITE_ACCESS:
		return storage.Access_READ_WRITE_ACCESS
	default:
		return storage.Access_NO_ACCESS
	}
}
