package authn

import (
	"context"
	"errors"
	"testing"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth"
	"github.com/stackrox/rox/pkg/auth/permissions"
	permissionMocks "github.com/stackrox/rox/pkg/auth/permissions/mocks"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/features"
	"github.com/stackrox/rox/pkg/grpc/authn/mocks"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

// newMockIdentity returns a mock identity exposing the given roles and service.
// The mock's controller is finished when the test/subtest bound to it completes,
// so the returned identity must not be used (stored or called) beyond that
// test/subtest's lifetime.
func newMockIdentity(it *testing.T, roles []permissions.ResolvedRole, service *storage.ServiceIdentity) Identity {
	ctrl := gomock.NewController(it)
	id := mocks.NewMockIdentity(ctrl)
	id.EXPECT().Roles().AnyTimes().Return(roles)
	id.EXPECT().Service().AnyTimes().Return(service)
	return id
}

func TestContextUpdater(t *testing.T) {
	for name, tc := range map[string]struct {
		setup       func(it *testing.T) (Identity, *ExtractorError)
		expectID    bool
		expectedErr error
	}{
		"No identity and no error yields no identity in the context": {
			setup: func(it *testing.T) (Identity, *ExtractorError) {
				return nil, nil
			},
			expectID:    false,
			expectedErr: errox.NoCredentials,
		},
		"Identity with roles is added to the context": {
			setup: func(it *testing.T) (Identity, *ExtractorError) {
				role := permissionMocks.NewMockResolvedRole(gomock.NewController(it))
				return newMockIdentity(it, []permissions.ResolvedRole{role}, nil), nil
			},
			expectID: true,
		},
		"Identity with no roles and no service is rejected with ErrNoValidRole": {
			setup: func(it *testing.T) (Identity, *ExtractorError) {
				return newMockIdentity(it, nil, nil), nil
			},
			expectID:    false,
			expectedErr: auth.ErrNoValidRole,
		},
		"Service identity with no roles is added to the context": {
			setup: func(it *testing.T) (Identity, *ExtractorError) {
				return newMockIdentity(it, nil, &storage.ServiceIdentity{}), nil
			},
			expectID: true,
		},
		"Service identity with roles is added to the context": {
			setup: func(it *testing.T) (Identity, *ExtractorError) {
				role := permissionMocks.NewMockResolvedRole(gomock.NewController(it))
				return newMockIdentity(it, []permissions.ResolvedRole{role}, &storage.ServiceIdentity{}), nil
			},
			expectID: true,
		},
		"Extractor error is translated to NoCredentials in the context": {
			setup: func(it *testing.T) (Identity, *ExtractorError) {
				return nil, NewExtractorError("test", "test msg", errors.New("root cause"))
			},
			expectID:    false,
			expectedErr: errox.NoCredentials,
		},
		"The combination of identity and extractor error is translated to NoCredentials in the context": {
			// Extractor error takes precedence over identity
			setup: func(it *testing.T) (Identity, *ExtractorError) {
				identity := newMockIdentity(it, nil, &storage.ServiceIdentity{})
				extractorError := NewExtractorError("test", "test msg", errors.New("root cause"))
				return identity, extractorError
			},
			expectID:    false,
			expectedErr: errox.NoCredentials,
		},
	} {
		t.Run(name, func(it *testing.T) {
			id, extractorErr := tc.setup(it)
			updater := ContextUpdater(&fakeExtractor{identity: id, err: extractorErr})

			type contextKey string
			origCtx := context.WithValue(it.Context(), contextKey("key"), "value")

			newCtx, err := updater(origCtx)
			// Extraction errors are communicated via the context, not the return value.
			assert.NoError(it, err)
			// The updater must not discard existing context values.
			assert.Equal(it, "value", newCtx.Value(contextKey("key")))

			idFromCtx, errFromCtx := IdentityFromContext(newCtx)
			if tc.expectID {
				assert.Same(it, id, idFromCtx)
				assert.NoError(it, errFromCtx)
				assert.Same(it, id, IdentityFromContextOrNil(newCtx))
			} else {
				assert.Nil(it, idFromCtx)
				assert.Nil(it, IdentityFromContextOrNil(newCtx))
			}
			if tc.expectedErr != nil {
				assert.ErrorIs(it, errFromCtx, tc.expectedErr)
			} else {
				assert.NoError(it, errFromCtx)
			}
		})
	}
}

func TestContextUpdaterStoresResolvedRolesInContextUnderFeatureFlag(t *testing.T) {
	globalMockCtrl := gomock.NewController(t)
	role1 := permissionMocks.NewMockResolvedRole(globalMockCtrl)
	role2 := permissionMocks.NewMockResolvedRole(globalMockCtrl)

	serviceIdentity := newMockIdentity(t, nil, &storage.ServiceIdentity{})
	identityWithRoles := newMockIdentity(t, []permissions.ResolvedRole{role1, role2}, nil)

	for name, tc := range map[string]struct {
		caseEnv  map[string]string
		identity Identity
		setup    func(it *testing.T) (Identity, []permissions.ResolvedRole)
		// expectRolesInCtx indicates whether resolved roles are stored in the
		// context; ResolvedRolesFromContext returns nil if they are not.
		expectedContextIdentity Identity
		expectedIdentityError   error
		expectedContextRoles    []permissions.ResolvedRole
		expectIDInCtx           bool
		expectRolesInCtx        bool
	}{
		"[no ACM delegation] Extractor yielding a nil identity stores neither identity nor roles in the context": {
			setup: func(it *testing.T) (Identity, []permissions.ResolvedRole) {
				return nil, nil
			},
			identity:                nil,
			expectedContextIdentity: nil,
			expectedIdentityError:   errox.NoCredentials,
			expectedContextRoles:    nil,
		},
		"[no ACM delegation] Extractor yielding a service identity stores the identity with no roles": {
			setup: func(it *testing.T) (Identity, []permissions.ResolvedRole) {
				return newMockIdentity(it, nil, &storage.ServiceIdentity{}), nil
			},
			expectIDInCtx:           true,
			expectRolesInCtx:        true,
			identity:                serviceIdentity,
			expectedContextIdentity: serviceIdentity,
			expectedIdentityError:   nil,
			expectedContextRoles:    nil,
		},
		"[no ACM delegation] Extractor yielding a user identity stores the identity but not yet its resolved roles": {
			setup: func(it *testing.T) (Identity, []permissions.ResolvedRole) {
				role1 := permissionMocks.NewMockResolvedRole(gomock.NewController(it))
				role2 := permissionMocks.NewMockResolvedRole(gomock.NewController(it))
				roles := []permissions.ResolvedRole{role1, role2}
				return newMockIdentity(it, roles, nil), roles
			},
			expectIDInCtx:           true,
			expectRolesInCtx:        true,
			identity:                identityWithRoles,
			expectedContextIdentity: identityWithRoles,
			expectedIdentityError:   nil,
			expectedContextRoles:    nil,
		},
		"[ACM delegation enabled] Extractor yielding a nil identity stores neither identity nor roles in the context": {
			caseEnv: map[string]string{features.ACMAccessControlDelegation.EnvVar(): "true"},
			setup: func(it *testing.T) (Identity, []permissions.ResolvedRole) {
				return nil, nil
			},
			identity:                nil,
			expectedContextIdentity: nil,
			expectedIdentityError:   errox.NoCredentials,
			expectedContextRoles:    nil,
		},
		"[ACM delegation enabled] Extractor yielding a service identity stores the identity with no roles": {
			caseEnv: map[string]string{features.ACMAccessControlDelegation.EnvVar(): "true"},
			setup: func(it *testing.T) (Identity, []permissions.ResolvedRole) {
				return newMockIdentity(it, nil, &storage.ServiceIdentity{}), nil
			},
			expectIDInCtx:           true,
			expectRolesInCtx:        true,
			identity:                serviceIdentity,
			expectedContextIdentity: serviceIdentity,
			expectedIdentityError:   nil,
			expectedContextRoles:    nil,
		},
		"[ACM delegation enabled] Extractor yielding a user identity stores the identity and its resolved roles": {
			caseEnv: map[string]string{features.ACMAccessControlDelegation.EnvVar(): "true"},
			setup: func(it *testing.T) (Identity, []permissions.ResolvedRole) {
				role1 := permissionMocks.NewMockResolvedRole(gomock.NewController(it))
				role2 := permissionMocks.NewMockResolvedRole(gomock.NewController(it))
				roles := []permissions.ResolvedRole{role1, role2}
				return newMockIdentity(it, roles, nil), roles
			},
			expectIDInCtx:           true,
			expectRolesInCtx:        true,
			identity:                identityWithRoles,
			expectedContextIdentity: identityWithRoles,
			expectedIdentityError:   nil,
			expectedContextRoles:    []permissions.ResolvedRole{role1, role2},
		},
	} {
		t.Run(name, func(it *testing.T) {
			for envVar, val := range tc.caseEnv {
				it.Setenv(envVar, val)
			}
			updater := ContextUpdater(&fakeExtractor{identity: tc.identity})

			newCtx, err := updater(it.Context())
			assert.NoError(it, err)

			idFromCtx, errFromCtx := IdentityFromContext(newCtx)
			if tc.expectedIdentityError != nil {
				assert.ErrorIs(it, errFromCtx, tc.expectedIdentityError)
				assert.Nil(it, idFromCtx)
			} else {
				assert.Nil(it, errFromCtx)
				assert.Same(it, tc.expectedContextIdentity, idFromCtx)
			}
			rolesFromCtx := permissions.ResolvedRolesFromContext(newCtx)
			assert.Equal(it, tc.expectedContextRoles, rolesFromCtx)
		})
	}
}

func TestContextUpdaterPreservesExtractorErrorAsCause(t *testing.T) {
	cause := NewExtractorError("test", "test msg", errors.New("root cause"))
	updater := ContextUpdater(&fakeExtractor{err: cause})

	newCtx, err := updater(t.Context())
	assert.NoError(t, err)

	id, ctxErr := IdentityFromContext(newCtx)
	assert.Nil(t, id)
	assert.ErrorIs(t, ctxErr, errox.NoCredentials)
	assert.ErrorIs(t, ctxErr, cause)
}

func TestContextUpdaterWithMultipleExtractors(t *testing.T) {
	role := permissionMocks.NewMockResolvedRole(gomock.NewController(t))

	t.Run("Extractors yielding no identity are skipped until one yields an identity", func(it *testing.T) {
		none := &fakeExtractor{}
		hit := &fakeExtractor{identity: newMockIdentity(it, []permissions.ResolvedRole{role}, nil)}

		newCtx, err := ContextUpdater(none, hit)(it.Context())
		assert.NoError(it, err)

		assert.Equal(it, 1, none.calls)
		assert.Equal(it, 1, hit.calls)
		id, ctxErr := IdentityFromContext(newCtx)
		assert.Same(it, hit.identity, id)
		assert.NoError(it, ctxErr)
	})

	t.Run("The first extractor yielding an identity wins", func(it *testing.T) {
		first := &fakeExtractor{identity: newMockIdentity(it, []permissions.ResolvedRole{role}, nil)}
		second := &fakeExtractor{identity: newMockIdentity(it, []permissions.ResolvedRole{role}, nil)}

		newCtx, err := ContextUpdater(first, second)(it.Context())
		assert.NoError(it, err)

		assert.Equal(it, 1, first.calls)
		assert.Zero(it, second.calls)
		id, ctxErr := IdentityFromContext(newCtx)
		assert.Same(it, first.identity, id)
		assert.NoError(it, ctxErr)
	})

	t.Run("An extractor error takes precedence over later extractors", func(it *testing.T) {
		failing := &fakeExtractor{err: NewExtractorError("test", "test msg", errors.New("root cause"))}
		succeeding := &fakeExtractor{identity: newMockIdentity(it, []permissions.ResolvedRole{role}, nil)}

		newCtx, err := ContextUpdater(failing, succeeding)(it.Context())
		assert.NoError(it, err)

		assert.Equal(it, 1, failing.calls)
		assert.Zero(it, succeeding.calls)
		id, ctxErr := IdentityFromContext(newCtx)
		assert.Nil(it, id)
		assert.ErrorIs(it, ctxErr, errox.NoCredentials)
	})

	t.Run("No extractors yields no identity in the context", func(it *testing.T) {
		newCtx, err := ContextUpdater()(it.Context())
		assert.NoError(it, err)

		id, ctxErr := IdentityFromContext(newCtx)
		assert.Nil(it, id)
		assert.ErrorIs(it, ctxErr, errox.NoCredentials)
	})

	t.Run("User identity without roles is rejected even if a service identity is available later", func(it *testing.T) {
		// Combined extractors stop at the first non-nil result, so a role-less
		// user identity is not rescued by a subsequent service identity.
		roleLess := &fakeExtractor{identity: newMockIdentity(it, nil, nil)}
		service := &fakeExtractor{identity: newMockIdentity(it, nil, &storage.ServiceIdentity{})}

		newCtx, err := ContextUpdater(roleLess, service)(it.Context())
		assert.NoError(it, err)

		assert.Equal(it, 1, roleLess.calls)
		assert.Zero(it, service.calls)
		id, ctxErr := IdentityFromContext(newCtx)
		assert.Nil(it, id)
		assert.ErrorIs(it, ctxErr, auth.ErrNoValidRole)
	})
}
