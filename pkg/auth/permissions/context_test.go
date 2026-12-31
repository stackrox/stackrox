package permissions

import (
	"context"
	"testing"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stretchr/testify/assert"
)

type testResolvedRole struct {
	name string
}

func (r testResolvedRole) GetRoleName() string {
	return r.name
}

func (r testResolvedRole) GetPermissions() map[string]storage.Access {
	return nil
}

func (r testResolvedRole) GetAccessScope() *storage.SimpleAccessScope {
	return nil
}

var _ ResolvedRole = (*testResolvedRole)(nil)

func TestContextWithResolvedRoles(t *testing.T) {
	resolvedRoles := []ResolvedRole{
		testResolvedRole{name: "role-1"},
		testResolvedRole{name: "role-2"},
	}

	cases := map[string]struct {
		ctx      func(it *testing.T) context.Context
		expected []ResolvedRole
	}{
		"context without resolved roles returns nil": {
			ctx:      func(it *testing.T) context.Context { return it.Context() },
			expected: nil,
		},
		"context with resolved roles returns them": {
			ctx: func(it *testing.T) context.Context {
				return ContextWithResolvedRoles(it.Context(), resolvedRoles)
			},
			expected: resolvedRoles,
		},
		"context with nil resolved roles returns nil": {
			ctx: func(it *testing.T) context.Context {
				return ContextWithResolvedRoles(it.Context(), nil)
			},
			expected: nil,
		},
	}

	for name, c := range cases {
		t.Run(name, func(it *testing.T) {
			assert.Equal(it, c.expected, ResolvedRolesFromContext(c.ctx(it)))
		})
	}
}
