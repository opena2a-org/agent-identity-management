package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// An API key acts as the user who created it, so it acts only while that
// user may hold a session and holds the role of a member or above. The rule
// is an allow-list: users.status and users.role admit values the constants do
// not name, and each of those, and the empty value, answers false.
func TestUser_CanActThroughAPIKey(t *testing.T) {
	deleted := time.Now()
	for _, tc := range []struct {
		name      string
		status    UserStatus
		role      UserRole
		deletedAt *time.Time
		want      bool
	}{
		{"active admin", "active", "admin", nil, true},
		{"active manager", "active", "manager", nil, true},
		{"active member", "active", "member", nil, true},
		{"pending member, as a session admits", "pending", "member", nil, true},
		{"active viewer", "active", "viewer", nil, false},
		{"deactivated member", "deactivated", "member", nil, false},
		{"suspended member", "suspended", "member", nil, false},
		{"empty status", "", "member", nil, false},
		{"unrecognised status", "archived", "member", nil, false},
		{"empty role", "active", "", nil, false},
		{"unrecognised role", "active", "owner", nil, false},
		{"role in another case", "active", "Admin", nil, false},
		{"deleted_at set", "active", "admin", &deleted, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user := &User{Status: tc.status, Role: tc.role, DeletedAt: tc.deletedAt}
			assert.Equal(t, tc.want, user.CanActThroughAPIKey())
			if tc.want {
				assert.True(t, user.CanHoldSession(), "a key acts for no user a session refuses")
			}
		})
	}

	var none *User
	assert.False(t, none.CanActThroughAPIKey(), "no user record")
}
