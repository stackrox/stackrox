package user

import (
	"context"

	"github.com/stackrox/rox/pkg/sac"
)

// elevatePermissionsForRoleMapper returns a child context of the given context
// elevated with sac.WithAllAccess, so the role mapper can fetch the role
// assignments regardless of the caller's own permissions.
func elevatePermissionsForRoleMapper(ctx context.Context) context.Context {
	return sac.WithAllAccess(ctx)
}
