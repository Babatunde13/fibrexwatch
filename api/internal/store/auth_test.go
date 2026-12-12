package store

import (
	"errors"
	"testing"
)

func TestParseRole(t *testing.T) {
	for _, value := range []string{"owner", "admin", "viewer"} {
		if role, err := ParseRole(value); err != nil || string(role) != value {
			t.Errorf("ParseRole(%q) = %q, %v", value, role, err)
		}
	}
	for _, value := range []string{"", "Owner", "root"} {
		if _, err := ParseRole(value); !errors.Is(err, ErrInvalidRole) {
			t.Errorf("ParseRole(%q) error = %v, want ErrInvalidRole", value, err)
		}
	}
}

func TestRoleAllows(t *testing.T) {
	cases := []struct {
		role, minimum Role
		want          bool
	}{
		{RoleViewer, RoleViewer, true},
		{RoleViewer, RoleAdmin, false},
		{RoleAdmin, RoleAdmin, true},
		{RoleAdmin, RoleOwner, false},
		{RoleOwner, RoleOwner, true},
		{RoleOwner, RoleViewer, true},
		{"", RoleViewer, false},
		{RoleOwner, "", false},
	}
	for _, tc := range cases {
		if got := tc.role.Allows(tc.minimum); got != tc.want {
			t.Errorf("%q.Allows(%q) = %v, want %v", tc.role, tc.minimum, got, tc.want)
		}
	}
}
