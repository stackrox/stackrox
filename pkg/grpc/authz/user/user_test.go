package user

import (
	"context"
	"fmt"
	"testing"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/generated/storage"
	authProviderMocks "github.com/stackrox/rox/pkg/auth/authproviders/mocks"
	"github.com/stackrox/rox/pkg/auth/permissions"
	permissionsMocks "github.com/stackrox/rox/pkg/auth/permissions/mocks"
	"github.com/stackrox/rox/pkg/auth/permissions/utils"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/grpc/authn"
	"github.com/stackrox/rox/pkg/grpc/authn/mocks"
	"github.com/stackrox/rox/pkg/sac"
	"github.com/stackrox/rox/pkg/testutils/roletest"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func Test_permissionChecker_Authorized(t *testing.T) {
	clusterScopedResource := permissions.ResourceMetadata{
		Resource: "dummy-1", Scope: permissions.ClusterScope,
	}
	nsScopedResource := permissions.ResourceMetadata{
		Resource: "dummy-2", Scope: permissions.NamespaceScope,
	}
	globalScopedResource := permissions.ResourceMetadata{
		Resource: "dummy-3", Scope: permissions.GlobalScope,
	}

	rolePermissions := map[string]storage.Access{
		string(clusterScopedResource.Resource): storage.Access_READ_WRITE_ACCESS,
	}
	testRoleWithPermissions := roletest.NewResolvedRoleWithDenyAll("Dummy", rolePermissions)
	testRoleWithNoPermissions := roletest.NewResolvedRoleWithDenyAll("Dummy", nil)
	testRoleWithEmptyPermissions := roletest.NewResolvedRoleWithDenyAll("Dummy", map[string]storage.Access{})

	id := mocks.NewMockIdentity(gomock.NewController(t))
	ctx := authn.ContextWithIdentity(t.Context(), id, t)
	id.EXPECT().Roles().Return([]permissions.ResolvedRole{testRoleWithPermissions}).AnyTimes()
	id.EXPECT().Permissions().Return(rolePermissions).AnyTimes()

	// There is a slight difference between idWithNoPermissions and
	// idWithEmptyPermissions in the way what Permissions() returns.
	// There is an assumption that identity implementations use nil when no
	// Roles are associated with the identity and empty map when Role(s) has
	// no permissions.

	idWithNoPermissions := mocks.NewMockIdentity(gomock.NewController(t))
	ctxWithNoPermissions := authn.ContextWithIdentity(t.Context(), idWithNoPermissions, t)
	idWithNoPermissions.EXPECT().Roles().Return([]permissions.ResolvedRole{testRoleWithNoPermissions}).AnyTimes()
	idWithNoPermissions.EXPECT().Permissions().Return(nil).AnyTimes()

	idWithEmptyPermissions := mocks.NewMockIdentity(gomock.NewController(t))
	ctxWithEmptyPermissions := authn.ContextWithIdentity(context.Background(), idWithEmptyPermissions, t)
	idWithEmptyPermissions.EXPECT().Roles().Return([]permissions.ResolvedRole{testRoleWithEmptyPermissions}).AnyTimes()
	idWithEmptyPermissions.EXPECT().Permissions().Return(map[string]storage.Access{}).AnyTimes()

	tests := []struct {
		name                string
		requiredPermissions []permissions.ResourceWithAccess
		ctx                 context.Context
		err                 error
	}{
		{
			name: "no ID in context => error",
			ctx:  context.Background(),
			err:  errox.NoCredentials,
		},
		{
			name: "permissions equal access => no error",
			requiredPermissions: []permissions.ResourceWithAccess{{
				Resource: clusterScopedResource, Access: storage.Access_READ_WRITE_ACCESS,
			}},
			ctx: ctx,
		},
		{
			name:                "authenticated with no permissions => no error",
			requiredPermissions: []permissions.ResourceWithAccess{},
			ctx:                 ctxWithEmptyPermissions,
		},
		{
			name:                "authenticated with no permissions and deny all scope => no error",
			requiredPermissions: []permissions.ResourceWithAccess{},
			ctx:                 sac.WithNoAccess(ctxWithEmptyPermissions),
		},
		{
			name: "built-in scoped authz check permissions not sufficient permissions",
			requiredPermissions: []permissions.ResourceWithAccess{{
				Resource: clusterScopedResource, Access: storage.Access_READ_WRITE_ACCESS,
			}, {
				Resource: nsScopedResource, Access: storage.Access_READ_ACCESS,
			}},
			ctx: sac.WithNoAccess(ctx),
			err: errox.NotAuthorized,
		},
		{
			name: "built-in scoped authz check permissions",
			requiredPermissions: []permissions.ResourceWithAccess{{
				Resource: clusterScopedResource, Access: storage.Access_READ_WRITE_ACCESS,
			}},
			ctx: sac.WithNoAccess(ctx),
		},
		{
			name: "built-in scoped authz check permissions but nil permissions in ID",
			requiredPermissions: []permissions.ResourceWithAccess{{
				Resource: clusterScopedResource, Access: storage.Access_READ_WRITE_ACCESS,
			}},
			ctx: sac.WithNoAccess(ctxWithNoPermissions),
			err: errox.NoCredentials,
		},
		{
			name: "built-in global scoped authz check permissions but nil permissions in ID",
			requiredPermissions: []permissions.ResourceWithAccess{{
				Resource: globalScopedResource, Access: storage.Access_READ_WRITE_ACCESS,
			}},
			ctx: sac.WithNoAccess(ctxWithNoPermissions),
			err: errox.NoCredentials,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(it *testing.T) {
			for subCaseName, acmAccessControlDelegationEnabled := range acmAccessControlDelegationEnabledCases {
				it.Run(subCaseName, func(iit *testing.T) {
					subCaseCtx := tt.ctx
					if acmAccessControlDelegationEnabled {
						iit.Setenv(features.ACMAccessControlDelegation.EnvVar(), "true")
						identity := authn.IdentityFromContextOrNil(subCaseCtx)
						if identity != nil {
							subCaseCtx = permissions.ContextWithResolvedRoles(subCaseCtx, identity.Roles())
						}
					}
					p := With(tt.requiredPermissions...)
					err := p.Authorized(subCaseCtx, "not used")
					assert.ErrorIs(iit, err, tt.err)

					// Once authentication is successful, Authenticated authorizer shall
					// not return errox.NotAuthorized in contrast to With authorizer;
					// otherwise the two should behave the same.
					a := Authenticated()
					err2 := a.Authorized(subCaseCtx, "not used")
					if errors.Is(err, errox.NotAuthorized) {
						assert.ErrorIs(iit, err2, nil)
					} else {
						assert.ErrorIs(iit, err2, tt.err)
					}
				})
			}
		})
	}
}

func Test_permissionChecker_EnrichContext(t *testing.T) {
	type ctxKey struct{}

	writeAccessibleResource := permissions.ResourceMetadata{
		Resource: permissions.Resource("writeaccessible"),
	}
	readAccessibleResource := permissions.ResourceMetadata{
		Resource: permissions.Resource("readaccessible"),
	}

	writePerms := utils.FromResourcesWithAccess(permissions.Modify(writeAccessibleResource))
	readPerms := utils.FromResourcesWithAccess(permissions.View(readAccessibleResource))

	roleWithWriteAccess := roletest.NewResolvedRoleWithDenyAll("Writer", writePerms)
	roleWithReadAccess := roletest.NewResolvedRoleWithDenyAll("Reader", readPerms)
	roleWithNoPermissions := roletest.NewResolvedRoleWithDenyAll("NoPerms", nil)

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
		setupCtx            func(it *testing.T) context.Context
		requiredPermissions []permissions.ResourceWithAccess
		methodName          string
		wantRoles           []permissions.ResolvedRole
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
		"resolved roles all satisfy the required permission": {
			setupCtx: func(it *testing.T) context.Context {
				return makeCtxWithRoleMapper(it, []permissions.ResolvedRole{roleWithWriteAccess}, nil)
			},
			requiredPermissions: []permissions.ResourceWithAccess{
				permissions.Modify(writeAccessibleResource),
			},
			methodName: "/some.Service/Method",
			wantRoles:  []permissions.ResolvedRole{roleWithWriteAccess},
		},
		"resolved roles partially satisfy the required permissions": {
			setupCtx: func(it *testing.T) context.Context {
				return makeCtxWithRoleMapper(it, []permissions.ResolvedRole{roleWithReadAccess, roleWithWriteAccess, roleWithNoPermissions}, nil)
			},
			requiredPermissions: []permissions.ResourceWithAccess{
				permissions.Modify(writeAccessibleResource),
			},
			methodName: "/some.Service/Method",
			wantRoles:  []permissions.ResolvedRole{roleWithWriteAccess},
		},
		"resolved roles satisfy one of the required permissions": {
			setupCtx: func(it *testing.T) context.Context {
				return makeCtxWithRoleMapper(it, []permissions.ResolvedRole{roleWithReadAccess}, nil)
			},
			requiredPermissions: []permissions.ResourceWithAccess{
				permissions.Modify(writeAccessibleResource),
				permissions.View(readAccessibleResource),
			},
			methodName: "/some.Service/Method",
			wantRoles:  []permissions.ResolvedRole{roleWithReadAccess},
		},
		"resolved roles satisfy none of the required permissions": {
			setupCtx: func(it *testing.T) context.Context {
				return makeCtxWithRoleMapper(it, []permissions.ResolvedRole{roleWithReadAccess, roleWithNoPermissions}, nil)
			},
			requiredPermissions: []permissions.ResourceWithAccess{
				permissions.Modify(writeAccessibleResource),
			},
			methodName: "/some.Service/Method",
			wantRoles:  []permissions.ResolvedRole{},
		},
		"role without permissions never matches": {
			setupCtx: func(it *testing.T) context.Context {
				return makeCtxWithRoleMapper(it, []permissions.ResolvedRole{roleWithNoPermissions}, nil)
			},
			requiredPermissions: []permissions.ResourceWithAccess{
				permissions.View(writeAccessibleResource),
			},
			methodName: "/some.Service/Method",
			wantRoles:  []permissions.ResolvedRole{},
		},
		// No required permissions corresponds to the Authenticated authorizer,
		// which must keep every resolved role.
		"no required permissions keeps all resolved roles": {
			setupCtx: func(it *testing.T) context.Context {
				return makeCtxWithRoleMapper(it, []permissions.ResolvedRole{roleWithReadAccess, roleWithNoPermissions}, nil)
			},
			methodName: "/some.Service/Method",
			wantRoles:  []permissions.ResolvedRole{roleWithReadAccess, roleWithNoPermissions},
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
					p := With(tt.requiredPermissions...)
					enriched := p.EnrichContext(ctx, tt.methodName)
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

func Test_permissionChecker_matchesAnyPermission(t *testing.T) {
	writeAccessibleResource := permissions.ResourceMetadata{
		Resource: permissions.Resource("writeaccessible"),
	}
	readAccessibleResource := permissions.ResourceMetadata{
		Resource: permissions.Resource("readaccessible"),
	}
	forbiddenResource := permissions.ResourceMetadata{
		Resource: permissions.Resource("forbidden"),
	}

	perms := utils.FromResourcesWithAccess(
		permissions.Modify(writeAccessibleResource),
		permissions.View(readAccessibleResource),
	)

	tests := map[string]struct {
		requiredPermissions []permissions.ResourceWithAccess
		rolePerms           map[string]storage.Access
		want                bool
	}{
		"no required permissions matches any role": {
			rolePerms: perms,
			want:      true,
		},
		"no required permissions matches a role without permissions": {
			rolePerms: nil,
			want:      true,
		},
		"role satisfying all required permissions": {
			requiredPermissions: []permissions.ResourceWithAccess{
				permissions.Modify(writeAccessibleResource),
				permissions.View(readAccessibleResource),
			},
			rolePerms: perms,
			want:      true,
		},
		"role satisfying one of the required permissions": {
			requiredPermissions: []permissions.ResourceWithAccess{
				permissions.Modify(writeAccessibleResource),
				permissions.View(forbiddenResource),
			},
			rolePerms: perms,
			want:      true,
		},
		"role satisfying none of the required permissions": {
			requiredPermissions: []permissions.ResourceWithAccess{
				permissions.View(forbiddenResource),
				permissions.Modify(forbiddenResource),
			},
			rolePerms: perms,
			want:      false,
		},
		"role without permissions never matches": {
			requiredPermissions: []permissions.ResourceWithAccess{
				permissions.View(writeAccessibleResource),
			},
			rolePerms: nil,
			want:      false,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(it *testing.T) {
			p := &permissionChecker{requiredPermissions: tt.requiredPermissions}
			assert.Equal(it, tt.want, p.matchesAnyPermission(tt.rolePerms))
		})
	}
}

func TestEvaluateAgainstPermissions(t *testing.T) {
	type expectation struct {
		view   bool
		modify bool
	}
	writeAccessibleResource := permissions.ResourceMetadata{
		Resource: permissions.Resource("writeaccessible"),
	}
	readAccessibleResource := permissions.ResourceMetadata{
		Resource: permissions.Resource("readaccessible"),
	}
	forbiddenResource := permissions.ResourceMetadata{
		Resource: permissions.Resource("forbidden"),
	}

	perms := utils.FromResourcesWithAccess(
		permissions.Modify(writeAccessibleResource),
		permissions.View(readAccessibleResource),
	)

	expectations := map[permissions.ResourceMetadata]expectation{
		writeAccessibleResource: {view: true, modify: true},
		readAccessibleResource:  {view: true},
		forbiddenResource:       {},
	}

	for resourceMetadata, exp := range expectations {
		t.Run(fmt.Sprintf("resource: %s", resourceMetadata), func(t *testing.T) {
			assert.Equal(t, exp.view, evaluateAgainstPermissions(perms, permissions.View(resourceMetadata)))
			assert.Equal(t, exp.modify, evaluateAgainstPermissions(perms, permissions.Modify(resourceMetadata)))
		})
	}
}
