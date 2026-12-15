package user

import (
	"context"
	"errors"
	"testing"

	"github.com/stackrox/rox/pkg/auth"
	authProviderMocks "github.com/stackrox/rox/pkg/auth/authproviders/mocks"
	"github.com/stackrox/rox/pkg/auth/permissions"
	permissionsMocks "github.com/stackrox/rox/pkg/auth/permissions/mocks"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/grpc/authn"
	"github.com/stackrox/rox/pkg/grpc/authn/mocks"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/testutils/roletest"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestWithRole_Authorized(t *testing.T) {
	const requiredRole = "Admin"

	makeCtx := func(it *testing.T, roles ...permissions.ResolvedRole) context.Context {
		ctrl := gomock.NewController(it)
		id := mocks.NewMockIdentity(ctrl)
		id.EXPECT().Roles().Return(roles).AnyTimes()
		return authn.ContextWithIdentity(it.Context(), id, it)
	}

	tests := map[string]struct {
		ctx     context.Context
		wantErr error
	}{
		"no identity in context": {
			ctx:     t.Context(),
			wantErr: errox.NoCredentials,
		},
		"identity with no roles": {
			ctx:     makeCtx(t),
			wantErr: auth.ErrNoValidRole,
		},
		"identity with matching role": {
			ctx: makeCtx(t, roletest.NewResolvedRoleWithDenyAll(requiredRole, nil)),
		},
		"identity with non-matching role": {
			ctx:     makeCtx(t, roletest.NewResolvedRoleWithDenyAll("Analyst", nil)),
			wantErr: errox.NotAuthorized,
		},
		"identity with multiple roles, one matches": {
			ctx: makeCtx(t,
				roletest.NewResolvedRoleWithDenyAll("Analyst", nil),
				roletest.NewResolvedRoleWithDenyAll(requiredRole, nil),
			),
		},
		"identity with multiple roles, none match": {
			ctx: makeCtx(t,
				roletest.NewResolvedRoleWithDenyAll("Analyst", nil),
				roletest.NewResolvedRoleWithDenyAll("Vuln Manager", nil),
			),
			wantErr: errox.NotAuthorized,
		},
		"method name is ignored": {
			ctx: makeCtx(t, roletest.NewResolvedRoleWithDenyAll(requiredRole, nil)),
		},
	}
	for name, tt := range tests {
		t.Run(name, func(it *testing.T) {
			for subCaseName, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
				it.Run(subCaseName, func(iit *testing.T) {
					ctx := tt.ctx
					if acmAccessControlDelegationEnabled {
						iit.Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
						identity := authn.IdentityFromContextOrNil(ctx)
						if identity != nil {
							ctx = permissions.ContextWithResolvedRoles(ctx, identity.Roles())
						}
					}
					err := WithRole(requiredRole).Authorized(ctx, "/some.Service/Method")
					assert.ErrorIs(iit, err, tt.wantErr)
				})
			}
		})
	}
}

func TestWithRole_EnrichContext(t *testing.T) {
	const requiredRole = "Admin"

	type ctxKey struct{}

	adminRole := roletest.NewResolvedRoleWithDenyAll(requiredRole, nil)
	analystRole := roletest.NewResolvedRoleWithDenyAll("Analyst", nil)
	vulnManagerRole := roletest.NewResolvedRoleWithDenyAll("Vuln Manager", nil)

	// makeCtxWithRoleMapper returns a context with an identity whose role mapper
	// resolves the given roles, or fails with the given error. It also verifies
	// that the role mapper is invoked with an elevated context.
	makeCtxWithRoleMapper := func(it *testing.T, resolvedRoles []permissions.ResolvedRole, mapperErr error) context.Context {
		ctrl := gomock.NewController(it)
		userDescriptor := &permissions.UserDescriptor{UserID: "user-id"}
		roleMapper := permissionsMocks.NewMockRoleMapper(ctrl)
		roleMapper.EXPECT().FromUserDescriptor(gomock.Any(), userDescriptor).DoAndReturn(
			func(mapperCtx context.Context, _ *permissions.UserDescriptor) ([]permissions.ResolvedRole, error) {
				// The role mapper must be invoked with elevated permissions, so it
				// can fetch role assignments regardless of the caller's own scopes.
				assert.True(it, sac.GlobalAccessScopeChecker(mapperCtx).IsAllowed())
				return resolvedRoles, mapperErr
			}).AnyTimes()
		provider := authProviderMocks.NewMockProvider(ctrl)
		provider.EXPECT().RoleMapper().Return(roleMapper).AnyTimes()
		id := mocks.NewMockIdentity(ctrl)
		id.EXPECT().ExternalAuthProvider().Return(provider).AnyTimes()
		id.EXPECT().UserDescriptor().Return(userDescriptor).AnyTimes()
		// The identity context deliberately has no access, so that the elevation
		// asserted above is meaningful.
		idCtx := sac.WithNoAccess(authn.ContextWithIdentity(context.WithValue(it.Context(), ctxKey{}, "v"), id, it))
		assert.False(it, sac.GlobalAccessScopeChecker(idCtx).IsAllowed())
		return idCtx
	}

	tests := map[string]struct {
		setupCtx   func(it *testing.T) context.Context
		methodName string
		wantRoles  []permissions.ResolvedRole
		// wantUnchanged indicates that the context is expected to be returned
		// unaltered even when the feature is enabled (abort paths).
		wantUnchanged bool
	}{
		"background context": {
			setupCtx:   func(it *testing.T) context.Context { return it.Context() },
			methodName: "/some.Service/Method",
		},
		"context with value but no identity": {
			setupCtx: func(it *testing.T) context.Context {
				return context.WithValue(it.Context(), ctxKey{}, "v")
			},
			methodName: "/some.Service/Method",
		},
		"empty method name": {
			setupCtx:   func(it *testing.T) context.Context { return it.Context() },
			methodName: "",
		},
		"role mapper returns an error": {
			setupCtx: func(it *testing.T) context.Context {
				return makeCtxWithRoleMapper(it, nil, errors.New("role mapping failed"))
			},
			methodName:    "/some.Service/Method",
			wantUnchanged: true,
		},
		"identity has no external auth provider": {
			setupCtx: func(it *testing.T) context.Context {
				ctrl := gomock.NewController(it)
				id := mocks.NewMockIdentity(ctrl)
				id.EXPECT().ExternalAuthProvider().Return(nil).AnyTimes()
				return sac.WithNoAccess(authn.ContextWithIdentity(context.WithValue(it.Context(), ctxKey{}, "v"), id, it))
			},
			methodName:    "/some.Service/Method",
			wantUnchanged: true,
		},
		"auth provider has no role mapper": {
			setupCtx: func(it *testing.T) context.Context {
				ctrl := gomock.NewController(it)
				provider := authProviderMocks.NewMockProvider(ctrl)
				provider.EXPECT().RoleMapper().Return(nil).AnyTimes()
				id := mocks.NewMockIdentity(ctrl)
				id.EXPECT().ExternalAuthProvider().Return(provider).AnyTimes()
				return sac.WithNoAccess(authn.ContextWithIdentity(context.WithValue(it.Context(), ctxKey{}, "v"), id, it))
			},
			methodName:    "/some.Service/Method",
			wantUnchanged: true,
		},
		"resolved roles contain only the required role": {
			setupCtx: func(it *testing.T) context.Context {
				return makeCtxWithRoleMapper(it, []permissions.ResolvedRole{adminRole}, nil)
			},
			methodName: "/some.Service/Method",
			wantRoles:  []permissions.ResolvedRole{adminRole},
		},
		"resolved roles contain the required role among others": {
			setupCtx: func(it *testing.T) context.Context {
				return makeCtxWithRoleMapper(it, []permissions.ResolvedRole{analystRole, adminRole, vulnManagerRole}, nil)
			},
			methodName: "/some.Service/Method",
			wantRoles:  []permissions.ResolvedRole{adminRole},
		},
		"resolved roles contain multiple instances of the required role": {
			setupCtx: func(it *testing.T) context.Context {
				return makeCtxWithRoleMapper(it, []permissions.ResolvedRole{adminRole, analystRole, adminRole}, nil)
			},
			methodName: "/some.Service/Method",
			wantRoles:  []permissions.ResolvedRole{adminRole, adminRole},
		},
		"resolved roles contain no matching role": {
			setupCtx: func(it *testing.T) context.Context {
				return makeCtxWithRoleMapper(it, []permissions.ResolvedRole{analystRole, vulnManagerRole}, nil)
			},
			methodName: "/some.Service/Method",
			wantRoles:  []permissions.ResolvedRole{},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(it *testing.T) {
			for subCaseName, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
				it.Run(subCaseName, func(iit *testing.T) {
					ctx := tt.setupCtx(iit)
					if acmAccessControlDelegationEnabled {
						iit.Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
					}
					enriched := WithRole(requiredRole).EnrichContext(ctx, tt.methodName)
					// The identity and any pre-existing context values must be preserved.
					assert.Equal(iit, authn.IdentityFromContextOrNil(ctx), authn.IdentityFromContextOrNil(enriched))
					if v := ctx.Value(ctxKey{}); v != nil {
						assert.Equal(iit, v, enriched.Value(ctxKey{}))
					}
					wantRoles := tt.wantRoles
					if tt.wantUnchanged || !acmAccessControlDelegationEnabled {
						// Abort paths return the context unchanged, and with the
						// feature disabled the context is always returned unchanged.
						assert.Equal(iit, ctx, enriched)
						wantRoles = nil
					}
					assert.Equal(iit, wantRoles, permissions.ResolvedRolesFromContext(enriched))
				})
			}
		})
	}
}

func TestRoleChecker_checkRole(t *testing.T) {
	const requiredRole = "Admin"
	checker := &roleChecker{roleName: requiredRole}

	tests := map[string]struct {
		roleNames []string
		wantErr   error
	}{
		"nil role list": {
			roleNames: nil,
			wantErr:   auth.ErrNoValidRole,
		},
		"empty role list": {
			roleNames: []string{},
			wantErr:   auth.ErrNoValidRole,
		},
		"single matching role": {
			roleNames: []string{requiredRole},
		},
		"single non-matching role": {
			roleNames: []string{"Analyst"},
			wantErr:   errox.NotAuthorized,
		},
		"multiple roles, one matches": {
			roleNames: []string{"Analyst", requiredRole, "Vuln Manager"},
		},
		"multiple roles, none match": {
			roleNames: []string{"Analyst", "Vuln Manager"},
			wantErr:   errox.NotAuthorized,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(it *testing.T) {
			assert.ErrorIs(it, checker.checkRole(tt.roleNames), tt.wantErr)
		})
	}
}

func TestWithRole_ReturnsAuthorizer(t *testing.T) {
	assert.NotNil(t, WithRole("Admin"))
}

// ErrNoValidRole wraps errox.NoCredentials — verify the wrapping is preserved.
func TestErrNoValidRole_WrapsNoCredentials(t *testing.T) {
	assert.ErrorIs(t, auth.ErrNoValidRole, errox.NoCredentials)
}
