package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/auth/domain"
	"github.com/anton1ks96/mykct-api/internal/platform/config"
)

// directoryStub - каталог со студентом, у которого чтение групп может сбоить.
type directoryStub struct {
	groupsErr error
}

func (d *directoryStub) Authenticate(context.Context, string, string) error { return nil }

func (d *directoryStub) GetByID(_ context.Context, userID, _ string) (*domain.User, error) {
	return &domain.User{ID: userID, Username: "Иванов Иван", Role: domain.RoleStudent}, nil
}

func (d *directoryStub) GetUserGroups(context.Context, string, string) (*domain.UserGroups, error) {
	if d.groupsErr != nil {
		return nil, d.groupsErr
	}
	return &domain.UserGroups{AcademicGroup: "ИТ25-11", Profile: "BE"}, nil
}

// sessionsStub запоминает сохранённую сессию; остальное в тесте входа не нужно.
type sessionsStub struct {
	saved *domain.RefreshSession
}

func (s *sessionsStub) Save(_ context.Context, session *domain.RefreshSession) error {
	s.saved = session
	return nil
}

func (s *sessionsStub) FindByTokenHash(context.Context, string) (*domain.RefreshSession, error) {
	return nil, domain.ErrSessionNotFound
}

func (s *sessionsStub) Rotate(context.Context, string, string, time.Time) (*domain.RefreshSession, error) {
	return nil, domain.ErrSessionNotFound
}

func (s *sessionsStub) Revoke(context.Context, string) error { return nil }

func (s *sessionsStub) RevokeAllByUser(context.Context, string) error { return nil }

func (s *sessionsStub) ActiveAcademicGroups(context.Context) ([]string, error) { return nil, nil }

func (s *sessionsStub) ActiveStudents(context.Context) ([]domain.ActiveStudent, error) {
	return nil, nil
}

// TestSignInGroupsAt - время снимка групп ставится, только если группы
// прочитались: пустой снимок после сбоя LDAP не свежее прежнего.
func TestSignInGroupsAt(t *testing.T) {
	cfg := config.AuthConfig{JWTSigningKey: "test-signing-key", AccessTokenTTL: time.Hour, RefreshTokenTTL: time.Hour}

	for _, tc := range []struct {
		name      string
		groupsErr error
		wantTime  bool
	}{
		{"группы прочитались", nil, true},
		{"сбой чтения групп", errors.New("ldap: connection reset"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessions := &sessionsStub{}
			svc := NewService(&directoryStub{groupsErr: tc.groupsErr}, sessions, cfg)

			out, err := svc.SignIn(context.Background(), SignInInput{UserID: "i25s0001", Password: "secret1"})
			if err != nil {
				t.Fatalf("SignIn() returned error: %v", err)
			}
			if got := !out.User.GroupsAt.IsZero(); got != tc.wantTime || !sessions.saved.GroupsAt.Equal(out.User.GroupsAt) {
				t.Errorf("user GroupsAt %v, session GroupsAt %v, want set = %v", out.User.GroupsAt, sessions.saved.GroupsAt, tc.wantTime)
			}

			// Следующие access-токены берут время из сессии
			if !sessions.saved.User().GroupsAt.Equal(sessions.saved.GroupsAt) {
				t.Errorf("session User() GroupsAt = %v, want %v", sessions.saved.User().GroupsAt, sessions.saved.GroupsAt)
			}
		})
	}
}
