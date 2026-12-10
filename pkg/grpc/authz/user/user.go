package user

import (
	"context"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/auth/permissions/utils"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/grpc/authn"
	"github.com/stackrox/rox/pkg/grpc/authz"
)

// With returns an authorizer that only authorizes users/tokens
// which satisfy all the given permissions.
func With(requiredPermissions ...permissions.ResourceWithAccess) authz.Authorizer {
	return &permissionChecker{requiredPermissions}
}

// Authenticated returns an authorizer that only authorizers authenticated
// users/tokens regardless what permissions they have.
func Authenticated() authz.Authorizer {
	// Relies on With implementation detail: no required permissions,
	// no checks to perform.
	return With()
}

var _ authz.Authorizer = (*permissionChecker)(nil)

type permissionChecker struct {
	requiredPermissions []permissions.ResourceWithAccess
}

// EnrichContext returns the input context unchanged.
func (p *permissionChecker) EnrichContext(ctx context.Context, _ string) context.Context {
	if features.ACMAccessControlDelegation.Enabled() {
		id, err := authn.IdentityFromContext(ctx)
		if err != nil {
			return ctx
		}
		authProvider := id.ExternalAuthProvider()
		if authProvider == nil {
			return ctx
		}
		roleMapper := authProvider.RoleMapper()
		if roleMapper == nil {
			return ctx
		}
		resolvedRoles, err := roleMapper.FromUserDescriptor(elevatePermissionsForRoleMapper(ctx), id.UserDescriptor())
		if err != nil {
			return ctx
		}
		// Restrict the user's roles to the minimal set needed for the service
		// request: any role granting at least one of the required permissions
		// contributes to the union check performed in Authorized.
		filteredRoles := make([]permissions.ResolvedRole, 0, len(resolvedRoles))
		for _, role := range resolvedRoles {
			if p.matchesAnyPermission(role.GetPermissions()) {
				filteredRoles = append(filteredRoles, role)
			}
		}
		return permissions.ContextWithResolvedRoles(ctx, filteredRoles)
	}
	return ctx
}

func (p *permissionChecker) Authorized(ctx context.Context, _ string) error {
	if features.ACMAccessControlDelegation.Enabled() {
		userRoles := permissions.ResolvedRolesFromContext(ctx)
		userPermissions := utils.NewUnionPermissions(userRoles)
		return p.checkPermissions(userPermissions)
	}
	// Pull the identity from the context.
	id, err := authn.IdentityFromContext(ctx)
	if err != nil {
		return err
	}

	// Check if the role has all the required permissions.
	return p.checkPermissions(id.Permissions())
}

func (p *permissionChecker) checkPermissions(rolePerms map[string]storage.Access) error {
	if rolePerms == nil {
		return errox.NoCredentials
	}
	for _, requiredPerm := range p.requiredPermissions {
		if !evaluateAgainstPermissions(rolePerms, requiredPerm) {
			return errox.NotAuthorized.CausedByf("%q for %q", requiredPerm.Access, requiredPerm.Resource)
		}
	}
	return nil
}

// matchesAnyPermission returns true if the given permissions satisfy at least
// one of the required permissions, unlike checkPermissions, which requires
// all of them to be satisfied.
// If no permissions are required, any role matches, mirroring the semantics
// of the Authenticated authorizer.
func (p *permissionChecker) matchesAnyPermission(rolePerms map[string]storage.Access) bool {
	for _, requiredPerm := range p.requiredPermissions {
		if evaluateAgainstPermissions(rolePerms, requiredPerm) {
			return true
		}
	}
	return len(p.requiredPermissions) == 0
}

func evaluateAgainstPermissions(perms map[string]storage.Access, perm permissions.ResourceWithAccess) bool {
	return perm.Resource.IsPermittedBy(perms, perm.Access)
}
