package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
)

// redmineTime - часы подставного Redmine.
var redmineTime = time.Date(2026, 11, 5, 11, 0, 0, 0, time.UTC)

// passwordUser отвечает на вход паролем пользователем с ключом key.
func passwordUser(key string) func(string, string) (*domain.User, time.Time, error) {
	return func(login, password string) (*domain.User, time.Time, error) {
		if password != "secret1" {
			return nil, time.Time{}, domain.ErrUnauthorized
		}
		return &domain.User{ID: 282, Login: login, Name: "Иванов Иван", APIKey: key}, redmineTime, nil
	}
}

// TestLinkStoresSealedKey - ключ сохраняется зашифрованным, курсор - по часам Redmine.
func TestLinkStoresSealedKey(t *testing.T) {
	redmine := &redmineStub{
		byPassword: passwordUser(fakeKey),
		current: func(key string, _ bool) (*domain.User, time.Time, error) {
			if key != fakeKey {
				t.Errorf("verified key %q", key)
			}
			return &domain.User{ID: 282}, redmineTime, nil
		},
	}
	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)

	view, err := svc.LinkWithPassword(context.Background(), "i25s0001", "secret1")
	if err != nil {
		t.Fatalf("LinkWithPassword() returned error: %v", err)
	}
	if !view.Linked || view.RedmineUser.ID != 282 || view.RedmineUser.Name != "Иванов Иван" {
		t.Errorf("unexpected view %+v", view)
	}

	saved := accounts.accounts["i25s0001"]
	if string(saved.SealedKey) == fakeKey || saved.APIKey != "" || !saved.PollCursor.Equal(redmineTime) {
		t.Fatalf("unexpected saved account %+v", saved)
	}
	if key, err := svc.sealer.Open(saved.SealedKey, "i25s0001"); err != nil || string(key) != fakeKey {
		t.Errorf("sealed key opens to %q, %v", key, err)
	}
	if _, err := svc.sealer.Open(saved.SealedKey, "i25s0002"); err == nil {
		t.Error("sealed key opens for another user")
	}
}

// TestLinkRetriesRevokedKey - ключ, сгоревший сразу после выдачи, берётся заново.
func TestLinkRetriesRevokedKey(t *testing.T) {
	keys := []string{fakeKey, otherKey}
	redmine := &redmineStub{
		byPassword: func(login, _ string) (*domain.User, time.Time, error) {
			key := keys[0]
			keys = keys[1:]
			return &domain.User{ID: 282, Login: login, APIKey: key}, redmineTime, nil
		},
		current: func(key string, _ bool) (*domain.User, time.Time, error) {
			if key == fakeKey {
				return nil, time.Time{}, domain.ErrUnauthorized
			}
			return &domain.User{ID: 282}, redmineTime, nil
		},
	}
	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)

	if _, err := svc.LinkWithPassword(context.Background(), "i25s0001", "secret1"); err != nil {
		t.Fatalf("LinkWithPassword() returned error: %v", err)
	}
	key, _ := svc.sealer.Open(accounts.accounts["i25s0001"].SealedKey, "i25s0001")
	if string(key) != otherKey || redmine.count("byPassword") != 2 {
		t.Errorf("stored key %q after %d sign-ins, want the second key", key, redmine.count("byPassword"))
	}
}

// TestLinkRejects - неверный пароль и чужая учётка не привязываются.
func TestLinkRejects(t *testing.T) {
	for _, tc := range []struct {
		name     string
		password string
		login    string
		want     error
	}{
		{"неверный пароль", "wrong", "i25s0001", domain.ErrInvalidCredentials},
		{"чужой логин", "secret1", "i25s0002", domain.ErrAccountMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redmine := &redmineStub{
				byPassword: func(_, password string) (*domain.User, time.Time, error) {
					return passwordUser(fakeKey)(tc.login, password)
				},
				current: func(string, bool) (*domain.User, time.Time, error) {
					return &domain.User{ID: 282}, redmineTime, nil
				},
			}
			accounts := newAccountsStub()
			svc := newTestService(t, redmine, accounts)

			if _, err := svc.LinkWithPassword(context.Background(), "i25s0001", tc.password); !errors.Is(err, tc.want) {
				t.Errorf("LinkWithPassword() error = %v, want %v", err, tc.want)
			}
			if len(accounts.accounts) != 0 {
				t.Error("rejected link was saved")
			}
		})
	}
}

// TestLinkQueue - полная очередь не блокирует вход, воркер привязывает из очереди.
func TestLinkQueue(t *testing.T) {
	redmine := &redmineStub{
		byPassword: passwordUser(fakeKey),
		current: func(string, bool) (*domain.User, time.Time, error) {
			return &domain.User{ID: 282}, redmineTime, nil
		},
	}
	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)
	svc.links = NewLinkQueue(1)

	done := make(chan struct{})
	go func() {
		svc.links.SignedIn("i25s0001", "secret1")
		svc.links.SignedIn("i25s0002", "secret1")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("SignedIn() blocked on a full queue")
	}

	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		svc.RunLinker(ctx)
		close(stopped)
	}()

	deadline := time.After(2 * time.Second)
	for {
		if _, err := accounts.Get(context.Background(), "i25s0001"); err == nil {
			break
		}
		select {
		case <-deadline:
			t.Fatal("queued link was not processed")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	<-stopped

	if _, err := accounts.Get(context.Background(), "i25s0002"); !errors.Is(err, domain.ErrNotLinked) {
		t.Error("job over the queue size was linked")
	}
}

// TestAccountVerifiesStaleKey - ключ, сброшенный в Redmine, выключает привязку.
func TestAccountVerifiesStaleKey(t *testing.T) {
	redmine := &redmineStub{
		current: func(string, bool) (*domain.User, time.Time, error) {
			return nil, time.Time{}, domain.ErrUnauthorized
		},
	}
	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)
	linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now().Add(-time.Hour))

	view, err := svc.Account(context.Background(), "i25s0001")
	if err != nil {
		t.Fatalf("Account() returned error: %v", err)
	}
	if view.Linked || accounts.accounts["i25s0001"].State != domain.AccountInvalid {
		t.Errorf("stale rejected key still linked: %+v, state %s", view, accounts.accounts["i25s0001"].State)
	}
}

// TestAccountSkipsFreshCheck - недавно проверенный ключ не дёргает Redmine, а
// недоступный Redmine не отвязывает.
func TestAccountSkipsFreshCheck(t *testing.T) {
	redmine := &redmineStub{}
	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)

	linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())
	if view, err := svc.Account(context.Background(), "i25s0001"); err != nil || !view.Linked {
		t.Fatalf("Account() = %+v, %v", view, err)
	}
	if redmine.count("current") != 0 {
		t.Error("fresh key was verified again")
	}

	linkedAccount(t, svc, accounts, "i25s0002", fakeKey, time.Now().Add(-time.Hour))
	if view, err := svc.Account(context.Background(), "i25s0002"); err != nil || !view.Linked {
		t.Errorf("unavailable Redmine unlinked the account: %+v, %v", view, err)
	}
}

// TestUnlink - отвязка удаляет ключ, повтор не ошибка.
func TestUnlink(t *testing.T) {
	accounts := newAccountsStub()
	svc := newTestService(t, &redmineStub{}, accounts)
	linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())

	for range 2 {
		if err := svc.Unlink(context.Background(), "i25s0001"); err != nil {
			t.Fatalf("Unlink() returned error: %v", err)
		}
	}
	if view, _ := svc.Account(context.Background(), "i25s0001"); view.Linked {
		t.Error("account is still linked")
	}
}

// TestQueuedLinkAfterUnlink - отвязка после входа отменяет привязку из очереди,
// а вход после отвязки привязывает снова.
func TestQueuedLinkAfterUnlink(t *testing.T) {
	redmine := &redmineStub{
		byPassword: passwordUser(fakeKey),
		current: func(string, bool) (*domain.User, time.Time, error) {
			return &domain.User{ID: 282}, redmineTime, nil
		},
	}
	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)

	signedIn := time.Now()
	if err := svc.Unlink(context.Background(), "i25s0001"); err != nil {
		t.Fatalf("Unlink() returned error: %v", err)
	}
	if _, err := svc.link(context.Background(), "i25s0001", "secret1", signedIn); !errors.Is(err, domain.ErrNotLinked) {
		t.Errorf("queued link after unlink error = %v, want ErrNotLinked", err)
	}
	if len(accounts.accounts) != 0 || redmine.count("byPassword") != 0 {
		t.Fatal("queued link resurrected the account after unlink")
	}

	if _, err := svc.link(context.Background(), "i25s0001", "secret1", time.Now().Add(time.Second)); err != nil {
		t.Errorf("sign-in after unlink error = %v, want linked", err)
	}
}

// TestUnavailableKeyCheck - недоступный Redmine при проверке ключа прерывает запрос
// сразу (503), но не отвязывает: состояние привязки берётся из базы.
func TestUnavailableKeyCheck(t *testing.T) {
	redmine := &redmineStub{}
	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)
	linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now().Add(-time.Hour))

	if _, err := svc.activeAccount(context.Background(), "i25s0001"); !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("activeAccount() error = %v, want ErrUnavailable", err)
	}
	view, err := svc.Account(context.Background(), "i25s0001")
	if err != nil || !view.Linked {
		t.Errorf("Account() = %+v, %v, want linked from the database", view, err)
	}
	if accounts.accounts["i25s0001"].State != domain.AccountActive {
		t.Error("unavailable Redmine invalidated the account")
	}
}

// TestRequestBudget - запрос к модулю ограничен бюджетом из конфига.
func TestRequestBudget(t *testing.T) {
	svc := newTestService(t, &redmineStub{}, newAccountsStub())
	svc.cfg.RequestBudget = 9 * time.Second

	ctx, cancel := svc.requestContext(context.Background())
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > 9*time.Second {
		t.Errorf("deadline = %v, %v, want within 9s", deadline, ok)
	}
}
