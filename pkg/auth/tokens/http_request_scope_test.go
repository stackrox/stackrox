package tokens

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateHTTPRequestScopeGroups(t *testing.T) {
	valid := func() []HTTPRequestScopes {
		return []HTTPRequestScopes{
			{"/v1/": {"GET"}},
			{"/v1/images": {"POST"}},
		}
	}
	groups := valid()
	require.NoError(t, ValidateHTTPRequestScopeGroups(groups))
	require.NoError(t, ValidateHTTPRequestScopeGroups(nil))

	for name, change := range map[string]func([]HTTPRequestScopes){
		"empty methods deny": func(g []HTTPRequestScopes) { g[1]["/v1/images"] = []string{} },
		"nil methods deny":   func(g []HTTPRequestScopes) { g[1]["/v1/images"] = nil },
		"same route across groups": func(g []HTTPRequestScopes) {
			g[1]["/v1/"] = []string{"GET"}
		},
		"unscoped first": func(g []HTTPRequestScopes) { g[0] = nil },
		"unscoped last":  func(g []HTTPRequestScopes) { g[1] = nil },
		"all unscoped":   func(g []HTTPRequestScopes) { g[0] = nil; g[1] = nil },
	} {
		t.Run(name, func(t *testing.T) {
			groups := valid()
			change(groups)
			require.NoError(t, ValidateHTTPRequestScopeGroups(groups))
		})
	}

	for name, change := range map[string]func([]HTTPRequestScopes){
		"empty scope":    func(g []HTTPRequestScopes) { g[1] = HTTPRequestScopes{} },
		"invalid path":   func(g []HTTPRequestScopes) { g[0] = HTTPRequestScopes{"/%76": {"GET"}} },
		"invalid method": func(g []HTTPRequestScopes) { g[0] = HTTPRequestScopes{"/": {"Get"}} },
		"duplicate method within group": func(g []HTTPRequestScopes) {
			g[0] = HTTPRequestScopes{"/": {"GET", "GET"}}
		},
		"too many paths across groups": func(g []HTTPRequestScopes) {
			for i := range 31 {
				g[0][fmt.Sprintf("/path%d", i)] = []string{"GET"}
			}
		},
		"too many methods across groups": func(g []HTTPRequestScopes) {
			for i := range 16 {
				g[0][fmt.Sprintf("/path%d", i)] = []string{"GET"}
				g[1][fmt.Sprintf("/path%d", i)] = []string{"GET"}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			groups := valid()
			change(groups)
			require.Error(t, ValidateHTTPRequestScopeGroups(groups))
		})
	}
}

func TestValidHTTPRequestScope(t *testing.T) {
	for name, scope := range map[string]HTTPRequestScope{
		"empty method":     {Path: "/metrics"},
		"lowercase method": {Method: "Get", Path: "/metrics"},
		"empty path":       {Method: "GET"},
		"relative path":    {Method: "GET", Path: "metrics"},
		"dot segment":      {Method: "GET", Path: "/v1/../metrics"},
		"encoded path":     {Method: "GET", Path: "/%6detrics"},
	} {
		t.Run(name, func(t *testing.T) { assert.False(t, ValidHTTPRequestScope(scope)) })
	}
	assert.True(t, ValidHTTPRequestScope(HTTPRequestScope{Method: "GET", Path: "/metrics"}))
	assert.True(t, ValidHTTPRequestScope(HTTPRequestScope{Method: "GET", Path: "/"}))
	assert.True(t, ValidHTTPRequestScope(HTTPRequestScope{Method: "GET", Path: "/v1/telemetry/"}))
}
