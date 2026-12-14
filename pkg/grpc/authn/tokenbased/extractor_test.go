package tokenbased

import (
	"testing"

	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/grpc/authn"
	"github.com/stackrox/rox/pkg/grpc/authz/user"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/testutils/roletest"
	"github.com/stretchr/testify/assert"
)

func TestTokenClusterReadAuthorization(t *testing.T) {
	emptyRole := roletest.NewResolvedRoleWithDenyAll("empty", nil)
	anotherEmptyRole := roletest.NewResolvedRoleWithDenyAll("also-empty", nil)
	check := user.With(permissions.View(resources.Cluster))
	for name, tc := range map[string]struct {
		roles []permissions.ResolvedRole
		want  error
	}{
		"no roles":             {nil, errox.NoCredentials},
		"one empty role":       {[]permissions.ResolvedRole{emptyRole}, errox.NotAuthorized},
		"multiple empty roles": {[]permissions.ResolvedRole{emptyRole, anotherEmptyRole}, errox.NotAuthorized},
	} {
		t.Run(name, func(t *testing.T) {
			id := &roleBasedIdentity{resolvedRoles: tc.roles}
			ctx := authn.ContextWithIdentity(t.Context(), id, t)
			assert.ErrorIs(t, check.Authorized(ctx, ""), tc.want)
		})
	}
}
