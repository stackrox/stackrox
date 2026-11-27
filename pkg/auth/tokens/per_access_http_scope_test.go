package tokens

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidatePerAccessHTTPScopes(t *testing.T) {
	valid := func() RoxClaims {
		return RoxClaims{
			InternalRoles: []*InternalRole{
				{HTTPRequestScopes: HTTPRequestScopes{"/v1/": {"GET"}}, Clusters: ClusterScopes{"cluster": {"namespace"}}},
				{HTTPRequestScopes: HTTPRequestScopes{"/v1/images": {"POST"}}, Clusters: ClusterScopes{"other": {"*"}}},
			},
		}
	}
	claims := valid()
	perAccess, err := ValidatePerAccessHTTPScopes(&claims)
	require.NoError(t, err)
	assert.True(t, perAccess)

	for name, change := range map[string]func(*RoxClaims){
		"empty methods deny": func(c *RoxClaims) { c.InternalRoles[1].HTTPRequestScopes["/v1/images"] = []string{} },
		"nil methods deny":   func(c *RoxClaims) { c.InternalRoles[1].HTTPRequestScopes["/v1/images"] = nil },
		"global HTTP scope": func(c *RoxClaims) {
			c.HTTPRequestScopes = HTTPRequestScopes{"/v1/": {"GET"}}
		},
		"same route across roles": func(c *RoxClaims) {
			c.InternalRoles[1].HTTPRequestScopes["/v1/"] = []string{"GET"}
		},
		"unscoped first": func(c *RoxClaims) { c.InternalRoles[0].HTTPRequestScopes = nil },
		"unscoped last":  func(c *RoxClaims) { c.InternalRoles[1].HTTPRequestScopes = nil },
	} {
		t.Run(name, func(t *testing.T) {
			claims := valid()
			change(&claims)
			perAccess, err := ValidatePerAccessHTTPScopes(&claims)
			require.NoError(t, err)
			assert.True(t, perAccess)
		})
	}

	for name, change := range map[string]func(*RoxClaims){
		"empty scope":    func(c *RoxClaims) { c.InternalRoles[1].HTTPRequestScopes = HTTPRequestScopes{} },
		"nil role":       func(c *RoxClaims) { c.InternalRoles[1] = nil },
		"invalid path":   func(c *RoxClaims) { c.InternalRoles[0].HTTPRequestScopes = HTTPRequestScopes{"/%76": {"GET"}} },
		"invalid method": func(c *RoxClaims) { c.InternalRoles[0].HTTPRequestScopes = HTTPRequestScopes{"/": {"Get"}} },
		"duplicate method within role": func(c *RoxClaims) {
			c.InternalRoles[0].HTTPRequestScopes = HTTPRequestScopes{"/": {"GET", "GET"}}
		},
		"too many roles including unscoped": func(c *RoxClaims) {
			for range 31 {
				c.InternalRoles = append(c.InternalRoles, &InternalRole{})
			}
		},
		"too many paths across roles": func(c *RoxClaims) {
			for i := range 31 {
				c.InternalRoles[0].HTTPRequestScopes[fmt.Sprintf("/path%d", i)] = []string{"GET"}
			}
		},
		"too many methods across roles": func(c *RoxClaims) {
			for i := range 16 {
				c.InternalRoles[0].HTTPRequestScopes[fmt.Sprintf("/path%d", i)] = []string{"GET"}
				c.InternalRoles[1].HTTPRequestScopes[fmt.Sprintf("/path%d", i)] = []string{"GET"}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			claims := valid()
			change(&claims)
			_, err := ValidatePerAccessHTTPScopes(&claims)
			require.Error(t, err)
		})
	}
}
