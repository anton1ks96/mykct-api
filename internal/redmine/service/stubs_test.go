package service

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/pkg/sealbox"
)

// fakeKey и otherKey - заведомо ненастоящие ключи API.
const (
	fakeKey  = "0123456789abcdef0123456789abcdef01234567"
	otherKey = "89abcdef0123456789abcdef0123456789abcdef"
)

// redmineStub - Redmine из функций теста; незаданный вызов - ErrUnavailable.
type redmineStub struct {
	mu         sync.Mutex
	calls      []string
	byPassword func(login, password string) (*domain.User, time.Time, error)
	current    func(key string, withMemberships bool) (*domain.User, time.Time, error)
	issues     func(key string, q domain.IssueQuery) (*domain.IssuePage, error)
	issue      func(key string, id int64) (*domain.Issue, error)
	journals   func(key string, id int64) (*domain.Issue, error)
	create     func(key string, in domain.NewIssue) (int64, error)
	update     func(key string, id int64, in domain.IssueUpdate) error
	project    func(key string, id int64) (*domain.Project, error)
	statuses   func(key string) ([]domain.Status, error)
}

func (r *redmineStub) record(call string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
}

func (r *redmineStub) count(call string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, c := range r.calls {
		if c == call {
			n++
		}
	}
	return n
}

func (r *redmineStub) CurrentUserByPassword(_ context.Context, login, password string) (*domain.User, time.Time, error) {
	r.record("byPassword")
	if r.byPassword == nil {
		return nil, time.Time{}, domain.ErrUnavailable
	}
	return r.byPassword(login, password)
}

func (r *redmineStub) CurrentUser(_ context.Context, key string, withMemberships bool) (*domain.User, time.Time, error) {
	r.record("current")
	if r.current == nil {
		return nil, time.Time{}, domain.ErrUnavailable
	}
	return r.current(key, withMemberships)
}

func (r *redmineStub) Issues(_ context.Context, key string, q domain.IssueQuery) (*domain.IssuePage, error) {
	r.record("issues")
	if r.issues == nil {
		return nil, domain.ErrUnavailable
	}
	return r.issues(key, q)
}

func (r *redmineStub) Issue(_ context.Context, key string, id int64) (*domain.Issue, error) {
	r.record("issue")
	if r.issue == nil {
		return nil, domain.ErrUnavailable
	}
	return r.issue(key, id)
}

func (r *redmineStub) IssueJournals(_ context.Context, key string, id int64) (*domain.Issue, error) {
	r.record("journals")
	if r.journals == nil {
		return nil, domain.ErrUnavailable
	}
	return r.journals(key, id)
}

func (r *redmineStub) CreateIssue(_ context.Context, key string, in domain.NewIssue) (int64, error) {
	r.record("create")
	if r.create == nil {
		return 0, domain.ErrUnavailable
	}
	return r.create(key, in)
}

func (r *redmineStub) UpdateIssue(_ context.Context, key string, id int64, in domain.IssueUpdate) error {
	r.record("update")
	if r.update == nil {
		return domain.ErrUnavailable
	}
	return r.update(key, id, in)
}

func (r *redmineStub) Project(_ context.Context, key string, id int64) (*domain.Project, error) {
	r.record("project")
	if r.project == nil {
		return nil, domain.ErrUnavailable
	}
	return r.project(key, id)
}

func (r *redmineStub) Statuses(_ context.Context, key string) ([]domain.Status, error) {
	r.record("statuses")
	if r.statuses == nil {
		return nil, domain.ErrUnavailable
	}
	return r.statuses(key)
}

// accountsStub - привязки в памяти с теми же правилами, что в SQL.
type accountsStub struct {
	mu       sync.Mutex
	accounts map[string]domain.Account
}

func newAccountsStub() *accountsStub {
	return &accountsStub{accounts: make(map[string]domain.Account)}
}

func (a *accountsStub) Upsert(_ context.Context, account *domain.Account) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	saved := *account
	saved.APIKey = ""
	saved.State = domain.AccountActive
	if old, ok := a.accounts[account.UserID]; ok && old.State == domain.AccountActive &&
		old.RedmineUserID == account.RedmineUserID {
		saved.PollCursor = old.PollCursor
		saved.DueCheckedOn = old.DueCheckedOn
	}
	a.accounts[account.UserID] = saved
	return nil
}

func (a *accountsStub) Get(_ context.Context, userID string) (*domain.Account, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	account, ok := a.accounts[userID]
	if !ok {
		return nil, domain.ErrNotLinked
	}
	return &account, nil
}

func (a *accountsStub) Delete(_ context.Context, userID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.accounts, userID)
	return nil
}

func (a *accountsStub) MarkInvalid(_ context.Context, userID string, sealedKey []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if account, ok := a.accounts[userID]; ok && bytes.Equal(account.SealedKey, sealedKey) {
		account.State = domain.AccountInvalid
		a.accounts[userID] = account
	}
	return nil
}

func (a *accountsStub) Touch(_ context.Context, userID string, verifiedAt, expiresAt time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if account, ok := a.accounts[userID]; ok && account.State == domain.AccountActive {
		account.VerifiedAt = verifiedAt
		account.ExpiresAt = expiresAt
		a.accounts[userID] = account
	}
	return nil
}

// testConfig - настройки модуля для тестов.
func testConfig() config.RedmineConfig {
	return config.RedmineConfig{
		Enabled:              true,
		URL:                  "https://pm.example",
		AccountTTL:           720 * time.Hour,
		PollInterval:         5 * time.Minute,
		CommentReminderDelay: 15 * time.Minute,
		DueReminderHour:      9,
		DueSkipStatusIDs:     []int64{3, 5},
	}
}

// newTestService собирает сервис на заглушках с настоящим шифрованием.
func newTestService(t *testing.T, redmine *redmineStub, accounts *accountsStub) *Service {
	t.Helper()

	box, err := sealbox.New(bytes.Repeat([]byte{9}, sealbox.KeySize))
	if err != nil {
		t.Fatalf("sealbox.New() returned error: %v", err)
	}

	return NewService(accounts, redmine, box, NewLinkQueue(4), testConfig())
}

// linkedAccount заводит активную привязку с ключом key, проверенную verifiedAt.
func linkedAccount(t *testing.T, svc *Service, accounts *accountsStub, userID string, key string, verifiedAt time.Time) {
	t.Helper()

	sealed, err := svc.sealer.Seal([]byte(key), userID)
	if err != nil {
		t.Fatalf("Seal() returned error: %v", err)
	}
	accounts.accounts[userID] = domain.Account{
		UserID:        userID,
		RedmineUserID: 282,
		RedmineName:   "Иванов Иван",
		SealedKey:     sealed,
		State:         domain.AccountActive,
		PollCursor:    verifiedAt,
		VerifiedAt:    verifiedAt,
		LinkedAt:      verifiedAt,
		ExpiresAt:     verifiedAt.Add(time.Hour),
	}
}
