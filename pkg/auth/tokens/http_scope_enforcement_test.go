package tokens

import (
	"net/url"
	"slices"
	"testing"

	"github.com/stackrox/rox/pkg/grpc/requestinfo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAllowsHTTPRequest(t *testing.T) {
	scopes := HTTPRequestScopes{
		"/metrics":       {"GET"},
		"/v1/telemetry/": {"GET"},
		"/api/graphql":   {"POST"},
	}
	for name, tc := range map[string]struct {
		method  string
		path    string
		rawPath string
		allowed bool
	}{
		"metrics":           {method: "GET", path: "/metrics", allowed: true},
		"query":             {method: "POST", path: "/api/graphql", allowed: true},
		"different method":  {method: "POST", path: "/metrics"},
		"different path":    {method: "GET", path: "/v1/metadata"},
		"prefix descendant": {method: "GET", path: "/v1/telemetry/config", allowed: true},
		"prefix confusion":  {method: "GET", path: "/v1/telemetry-other/config"},
		"exact confusion":   {method: "GET", path: "/metrics/other"},
		"dot segment":       {method: "GET", path: "/v1/telemetry/../metadata"},
		"duplicate slash":   {method: "GET", path: "/v1/telemetry//config"},
		"encoded segment":   {method: "GET", path: "/metrics", rawPath: "/%6detrics"},
		"encoded slash":     {method: "GET", path: "/v1/telemetry/config", rawPath: "/v1%2Ftelemetry/config"},
		"backslash":         {method: "GET", path: "/v1/telemetry/\\config"},
	} {
		t.Run(name, func(t *testing.T) {
			ri := requestinfo.RequestInfo{HTTPRequest: &requestinfo.HTTPRequest{
				Method: tc.method,
				URL:    &url.URL{Path: tc.path, RawPath: tc.rawPath},
			}}
			assert.Equal(t, tc.allowed, AllowsHTTPRequest(scopes, ri))
		})
	}
	assert.False(t, AllowsHTTPRequest(scopes, requestinfo.RequestInfo{}))
	assert.False(t, AllowsHTTPRequest(nil, requestinfo.RequestInfo{HTTPRequest: &requestinfo.HTTPRequest{
		Method: "GET", URL: &url.URL{Path: "/metrics"},
	}}))
}

func TestAllowsHTTPRequestMostSpecificPath(t *testing.T) {
	scopes := HTTPRequestScopes{
		"/":              {"GET"},
		"/path/":         {"GET", "POST"},
		"/path/subpath":  {"GET"},
		"/path/blocked/": {},
	}
	for name, tc := range map[string]struct {
		method  string
		path    string
		rawPath string
		allowed bool
	}{
		"root path":            {method: "GET", path: "/", allowed: true},
		"root prefix":          {method: "GET", path: "/other", allowed: true},
		"root wrong method":    {method: "POST", path: "/other"},
		"root encoded path":    {method: "GET", path: "/metrics", rawPath: "/%6detrics"},
		"exact path GET":       {method: "GET", path: "/path/subpath", allowed: true},
		"exact path POST":      {method: "POST", path: "/path/subpath"},
		"prefix descendant":    {method: "POST", path: "/path/another", allowed: true},
		"prefix itself":        {method: "POST", path: "/path/", allowed: true},
		"empty methods GET":    {method: "GET", path: "/path/blocked/item"},
		"empty methods POST":   {method: "POST", path: "/path/blocked/item"},
		"empty methods prefix": {method: "GET", path: "/path/blocked/"},
		"unrelated endpoint":   {method: "POST", path: "/pathology"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.allowed, AllowsHTTPRequest(scopes, requestinfo.RequestInfo{
				HTTPRequest: &requestinfo.HTTPRequest{Method: tc.method, URL: &url.URL{Path: tc.path, RawPath: tc.rawPath}},
			}))
		})
	}
}

func TestScopedRolesForHTTPRequestMixedScopes(t *testing.T) {
	unscoped := &InternalRole{RoleName: "unscoped"}
	broad := &InternalRole{RoleName: "broad", HTTPRequestScopes: HTTPRequestScopes{"/v1/": {"GET"}}}
	specific := &InternalRole{RoleName: "specific", HTTPRequestScopes: HTTPRequestScopes{"/v1/images": {"POST"}}}
	sameRoute := &InternalRole{RoleName: "same route", HTTPRequestScopes: HTTPRequestScopes{"/v1/images": {"POST"}}}
	for order, roles := range map[string][]*InternalRole{
		"unscoped first": {unscoped, broad, specific, sameRoute},
		"unscoped last":  {broad, specific, sameRoute, unscoped},
	} {
		t.Run(order, func(t *testing.T) {
			for name, tc := range map[string]struct {
				request  *requestinfo.HTTPRequest
				selected []*InternalRole
			}{
				"broad": {
					request:  &requestinfo.HTTPRequest{Method: "GET", URL: &url.URL{Path: "/v1/deployments"}},
					selected: []*InternalRole{unscoped, broad},
				},
				"same route union": {
					request:  &requestinfo.HTTPRequest{Method: "POST", URL: &url.URL{Path: "/v1/images"}},
					selected: []*InternalRole{unscoped, specific, sameRoute},
				},
				"no fallback": {
					request:  &requestinfo.HTTPRequest{Method: "GET", URL: &url.URL{Path: "/v1/images"}},
					selected: []*InternalRole{unscoped},
				},
				"unmatched": {
					request:  &requestinfo.HTTPRequest{Method: "GET", URL: &url.URL{Path: "/other"}},
					selected: []*InternalRole{unscoped},
				},
				"encoded path": {
					request: &requestinfo.HTTPRequest{Method: "POST",
						URL: &url.URL{Path: "/v1/images", RawPath: "/v1/%69mages"}},
					selected: []*InternalRole{unscoped},
				},
				"direct gRPC": {selected: []*InternalRole{unscoped}},
			} {
				t.Run(name, func(t *testing.T) {
					before := slices.Clone(roles)
					selected := ScopedRolesForHTTPRequest(roles, requestinfo.RequestInfo{HTTPRequest: tc.request})
					assert.ElementsMatch(t, tc.selected, selected)
					assert.Equal(t, before, roles)
				})
			}
		})
	}
}

func TestScopedRolesForHTTPRequestMostSpecificPath(t *testing.T) {
	roles := []*InternalRole{
		{RoleName: "broad", HTTPRequestScopes: HTTPRequestScopes{"/v1/": {"GET"}}},
		{RoleName: "specific", HTTPRequestScopes: HTTPRequestScopes{"/v1/images": {"POST"}}},
		{RoleName: "denied", HTTPRequestScopes: HTTPRequestScopes{"/v1/blocked/": {}}},
	}
	for name, tc := range map[string]struct {
		method, path, rawPath string
		selected              string
	}{
		"broad":           {method: "GET", path: "/v1/deployments", selected: "broad"},
		"specific":        {method: "POST", path: "/v1/images", selected: "specific"},
		"no fallback":     {method: "GET", path: "/v1/images"},
		"encoded path":    {method: "POST", path: "/v1/images", rawPath: "/v1/%69mages"},
		"unmatched":       {method: "GET", path: "/other"},
		"explicit denial": {method: "GET", path: "/v1/blocked/item"},
	} {
		t.Run(name, func(t *testing.T) {
			selected := ScopedRolesForHTTPRequest(roles, requestinfo.RequestInfo{HTTPRequest: &requestinfo.HTTPRequest{
				Method: tc.method, URL: &url.URL{Path: tc.path, RawPath: tc.rawPath},
			}})
			if tc.selected == "" {
				assert.Empty(t, selected)
			} else {
				require.Len(t, selected, 1)
				assert.Equal(t, tc.selected, selected[0].RoleName)
			}
		})
	}
	assert.Empty(t, ScopedRolesForHTTPRequest(roles, requestinfo.RequestInfo{}))
}
