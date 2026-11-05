package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
)

// TestResetKeyLooksAnonymous - сброшенный ключ Redmine считает анонимом: пустой список
// или 404 перепроверяют ключ, и пользователь видит «не привязан», а не «задач нет».
func TestResetKeyLooksAnonymous(t *testing.T) {
	for _, tc := range []struct {
		name     string
		keyValid bool
		call     func(*Service) error
		want     error
	}{
		{"пустой список, ключ сброшен", false, func(s *Service) error {
			_, err := s.Issues(context.Background(), "i25s0001", ListIssuesInput{})
			return err
		}, domain.ErrNotLinked},
		{"пустой список, ключ рабочий", true, func(s *Service) error {
			_, err := s.Issues(context.Background(), "i25s0001", ListIssuesInput{})
			return err
		}, nil},
		{"404, ключ сброшен", false, func(s *Service) error {
			_, err := s.Issue(context.Background(), "i25s0001", 1)
			return err
		}, domain.ErrNotLinked},
		{"404, ключ рабочий", true, func(s *Service) error {
			_, err := s.Issue(context.Background(), "i25s0001", 1)
			return err
		}, domain.ErrIssueNotFound},
		{"403 проекта, ключ сброшен", false, func(s *Service) error {
			_, err := s.Project(context.Background(), "i25s0001", 1)
			return err
		}, domain.ErrNotLinked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redmine := &redmineStub{
				issues:  func(string, domain.IssueQuery) (*domain.IssuePage, error) { return &domain.IssuePage{}, nil },
				issue:   func(string, int64) (*domain.Issue, error) { return nil, domain.ErrNotFound },
				project: func(string, int64) (*domain.Project, error) { return nil, domain.ErrForbidden },
				current: func(string, bool) (*domain.User, time.Time, error) {
					if tc.keyValid {
						return &domain.User{ID: 282}, time.Now(), nil
					}
					return nil, time.Time{}, domain.ErrUnauthorized
				},
			}
			accounts := newAccountsStub()
			svc := newTestService(t, redmine, accounts)
			// Проверен 2 минуты назад: свежее плановой проверки, но старше перепроверки
			linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now().Add(-2*time.Minute))

			if err := tc.call(svc); !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if invalid := accounts.accounts["i25s0001"].State == domain.AccountInvalid; invalid == tc.keyValid {
				t.Errorf("invalidated = %v with valid key = %v", invalid, tc.keyValid)
			}
			if redmine.count("current") != 1 {
				t.Errorf("key checked %d times, want once", redmine.count("current"))
			}
		})
	}
}

// TestIssuesProjectErrors - фильтр по несуществующему или закрытому проекту -
// «проект не найден», а не 500.
func TestIssuesProjectErrors(t *testing.T) {
	for _, redmineErr := range []error{domain.ErrNotFound, domain.ErrForbidden} {
		redmine := &redmineStub{issues: func(string, domain.IssueQuery) (*domain.IssuePage, error) { return nil, redmineErr }}
		accounts := newAccountsStub()
		svc := newTestService(t, redmine, accounts)
		linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())

		_, err := svc.Issues(context.Background(), "i25s0001", ListIssuesInput{Scope: ScopeAll, ProjectID: 777})
		if !errors.Is(err, domain.ErrProjectNotFound) {
			t.Errorf("Issues() with %v error = %v, want ErrProjectNotFound", redmineErr, err)
		}
	}
}

// TestRecheckToleratesUnavailable - перепроверка ключа после пустого списка при
// недоступном Redmine не превращает удачный ответ в ошибку.
func TestRecheckToleratesUnavailable(t *testing.T) {
	redmine := &redmineStub{issues: func(string, domain.IssueQuery) (*domain.IssuePage, error) { return &domain.IssuePage{}, nil }}
	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)
	linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now().Add(-2*time.Minute))

	if list, err := svc.Issues(context.Background(), "i25s0001", ListIssuesInput{}); err != nil || len(list.Issues) != 0 {
		t.Errorf("Issues() = %+v, %v, want an empty list", list, err)
	}
}

// TestStatusesRetry - неудачная загрузка статусов не повторяется на каждой
// карточке, а через минуту - повторяется.
func TestStatusesRetry(t *testing.T) {
	now := time.Now()
	fail := true
	redmine := &redmineStub{
		statuses: func(string) ([]domain.Status, error) {
			if fail {
				return nil, domain.ErrUnavailable
			}
			return []domain.Status{{ID: 3, Name: "Review"}}, nil
		},
	}
	svc := newTestService(t, redmine, newAccountsStub())
	svc.now = func() time.Time { return now }

	for range 3 {
		if names := svc.statusNames(context.Background(), fakeKey); names != nil {
			t.Fatalf("names = %v after a failure", names)
		}
	}
	if redmine.count("statuses") != 1 {
		t.Errorf("statuses fetched %d times after a failure, want once", redmine.count("statuses"))
	}

	fail = false
	now = now.Add(statusesRetry)
	if names := svc.statusNames(context.Background(), fakeKey); names[3] != "Review" {
		t.Errorf("names after retry = %v", names)
	}
}
