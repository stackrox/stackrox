package tokens

import "github.com/pkg/errors"

// ValidatePerAccessHTTPScopes validates tokens with at least one HTTP-scoped role.
// Other roles may have nil scopes, imposing no additional HTTP restriction.
// Per-access scopes further restrict any token-wide HTTP scopes. Empty method
// lists deny the matching path, using specificity independently of token-wide scopes.
func ValidatePerAccessHTTPScopes(claims *RoxClaims) (bool, error) {
	if claims == nil {
		return false, nil
	}
	perAccess := false
	for _, role := range claims.InternalRoles {
		if role != nil && role.HTTPRequestScopes != nil {
			perAccess = true
		}
	}
	if !perAccess {
		return false, nil
	}
	if len(claims.InternalRoles) > 32 {
		return false, errors.New("too many HTTP-scoped roles")
	}
	groups := make([]HTTPRequestScopes, 0, len(claims.InternalRoles))
	for _, role := range claims.InternalRoles {
		if role == nil {
			return false, errors.New("per-access roles must be non-nil")
		}
		groups = append(groups, role.HTTPRequestScopes)
	}
	if err := ValidateHTTPRequestScopeGroups(groups); err != nil {
		return false, err
	}
	return true, nil
}
