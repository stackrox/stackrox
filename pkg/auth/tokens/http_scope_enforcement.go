package tokens

import (
	"slices"

	"github.com/stackrox/rox/pkg/grpc/requestinfo"
)

// AllowsHTTPRequest checks the signed HTTP scope against trusted request information.
// The most specific matching path determines the permitted methods. An
// empty method list denies that path, even if a broader prefix allows it.
// An ambiguous URL fails closed.
func AllowsHTTPRequest(scopes HTTPRequestScopes, ri requestinfo.RequestInfo) bool {
	bestPath := MostSpecificHTTPPath([]HTTPRequestScopes{scopes}, ri)
	if bestPath == "" {
		return false
	}
	return slices.Contains(scopes[bestPath], ri.HTTPRequest.Method)
}

// ScopedRolesForHTTPRequest selects roles with nil HTTP scopes and scoped roles
// permitted for the most specific matching path and method. A direct gRPC
// request selects only roles with nil HTTP scopes.
func ScopedRolesForHTTPRequest(roles []*InternalRole, ri requestinfo.RequestInfo) []*InternalRole {
	groups := make([]HTTPRequestScopes, 0, len(roles))
	for _, role := range roles {
		if role != nil {
			groups = append(groups, role.HTTPRequestScopes)
		}
	}
	path := MostSpecificHTTPPath(groups, ri)
	var selected []*InternalRole
	for _, role := range roles {
		if role != nil && (role.HTTPRequestScopes == nil ||
			(path != "" && slices.Contains(role.HTTPRequestScopes[path], ri.HTTPRequest.Method))) {
			selected = append(selected, role)
		}
	}
	return selected
}
