package tokenbased

import (
	"testing"

	"github.com/stackrox/rox/pkg/auth/permissions"
	"github.com/stretchr/testify/assert"
)

func TestUserDescriptor(t *testing.T) {
	for name, tc := range map[string]struct {
		id       *roleBasedIdentity
		expected *permissions.UserDescriptor
	}{
		"identity with attributes": {
			id: &roleBasedIdentity{
				uid:        "auth-token:" + testID,
				attributes: map[string][]string{"role": {roleName1}, "name": {testName}},
			},
			expected: &permissions.UserDescriptor{
				UserID:     "auth-token:" + testID,
				Attributes: map[string][]string{"role": {roleName1}, "name": {testName}},
			},
		},
		"identity without attributes": {
			id:       &roleBasedIdentity{uid: "sso:" + mockSourceID + ":" + externalUserID},
			expected: &permissions.UserDescriptor{UserID: "sso:" + mockSourceID + ":" + externalUserID},
		},
		"nil identity": {
			id:       nil,
			expected: nil,
		},
	} {
		t.Run(name, func(it *testing.T) {
			assert.Equal(it, tc.expected, tc.id.UserDescriptor())
		})
	}
}
