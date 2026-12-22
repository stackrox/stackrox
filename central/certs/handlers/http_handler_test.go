package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stackrox/rox/pkg/defaults/accesscontrol"
	"github.com/stackrox/rox/pkg/grpc/authn"
	"github.com/stackrox/rox/pkg/grpc/authn/mocks"
	"github.com/stackrox/rox/pkg/sac/resources"
	"github.com/stackrox/rox/pkg/testutils/roletest"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func TestKeyBackupRoutesRequireAdmin(t *testing.T) {
	tests := map[string]struct {
		role       string
		wantStatus int
	}{
		"anonymous":                  {wantStatus: http.StatusUnauthorized},
		"Sensor Creator":             {role: accesscontrol.SensorCreator, wantStatus: http.StatusForbidden},
		"custom Administration READ": {role: "Custom", wantStatus: http.StatusForbidden},
		"Admin":                      {role: accesscontrol.Admin, wantStatus: http.StatusNoContent},
	}
	stub := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	for _, route := range KeyBackupRoutes(stub, stub) {
		t.Run(route.Route, func(t *testing.T) {
			for name, tt := range tests {
				t.Run(name, func(t *testing.T) {
					ctx := t.Context()
					if tt.role != "" {
						perms := map[string]storage.Access{resources.Administration.String(): storage.Access_READ_ACCESS}
						role := roletest.NewResolvedRoleWithDenyAll(tt.role, perms)
						id := mocks.NewMockIdentity(gomock.NewController(t))
						id.EXPECT().Roles().Return([]permissions.ResolvedRole{role}).AnyTimes()
						id.EXPECT().Permissions().Return(perms).AnyTimes()
						ctx = authn.ContextWithIdentity(ctx, id, t)
					}

					req := httptest.NewRequestWithContext(ctx, http.MethodGet, route.Route, nil)
					resp := httptest.NewRecorder()
					route.Handler(func(h http.Handler) http.Handler { return h }).ServeHTTP(resp, req)
					assert.Equal(t, tt.wantStatus, resp.Code)
				})
			}
		})
	}
}
