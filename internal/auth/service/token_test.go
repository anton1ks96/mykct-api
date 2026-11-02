package service

import (
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/auth/domain"
)

func TestAccessTokenCarriesGroupsAtAndExpiry(t *testing.T) {
	m := newTokenManager("test-signing-key", time.Hour)
	groupsAt := time.Date(2026, time.September, 2, 10, 0, 0, 0, time.UTC)

	token, err := m.newAccessToken(&domain.UserExtended{ID: "i25s0001", Role: domain.RoleStudent, GroupsAt: groupsAt})
	if err != nil {
		t.Fatalf("newAccessToken: %v", err)
	}

	user, err := m.parseAccessToken(token)
	if err != nil {
		t.Fatalf("parseAccessToken: %v", err)
	}
	if !user.GroupsAt.Equal(groupsAt) {
		t.Fatalf("GroupsAt = %v, want %v", user.GroupsAt, groupsAt)
	}
	if left := time.Until(user.ExpiresAt); left <= 59*time.Minute || left > time.Hour {
		t.Fatalf("ExpiresAt in %v, want about an hour", left)
	}
}

func TestAccessTokenWithoutGroupsAt(t *testing.T) {
	m := newTokenManager("test-signing-key", time.Hour)

	token, err := m.newAccessToken(&domain.UserExtended{ID: "i25s0001"})
	if err != nil {
		t.Fatalf("newAccessToken: %v", err)
	}

	user, err := m.parseAccessToken(token)
	if err != nil {
		t.Fatalf("parseAccessToken: %v", err)
	}
	if !user.GroupsAt.IsZero() {
		t.Fatalf("GroupsAt = %v, want zero", user.GroupsAt)
	}
}
