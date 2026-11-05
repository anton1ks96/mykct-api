package service

import (
	"bytes"
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	authdomain "github.com/anton1ks96/mykct-api/internal/auth/domain"
	notificationservice "github.com/anton1ks96/mykct-api/internal/notification/service"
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

func (a *accountsStub) Pollable(_ context.Context, userIDs []string) ([]domain.Account, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []domain.Account
	for _, id := range userIDs {
		if account, ok := a.accounts[id]; ok && account.State == domain.AccountActive {
			out = append(out, account)
		}
	}
	return out, nil
}

func (a *accountsStub) AdvanceCursor(_ context.Context, userID string, cursor time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if account, ok := a.accounts[userID]; ok && cursor.After(account.PollCursor) {
		account.PollCursor = cursor
		a.accounts[userID] = account
	}
	return nil
}

func (a *accountsStub) MarkDueChecked(_ context.Context, userID, day string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if account, ok := a.accounts[userID]; ok {
		account.DueCheckedOn = day
		a.accounts[userID] = account
	}
	return nil
}

// notificationsStub - очередь push в памяти с теми же правилами, что в SQL.
type notificationsStub struct {
	mu    sync.Mutex
	items []domain.Notification
	sent  map[string]bool
}

func newNotificationsStub() *notificationsStub {
	return &notificationsStub{sent: make(map[string]bool)}
}

func (n *notificationsStub) Add(_ context.Context, items []domain.Notification) (int, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	added := 0
	for _, item := range items {
		if !slices.ContainsFunc(n.items, func(x domain.Notification) bool {
			return x.UserID == item.UserID && x.Key == item.Key
		}) {
			n.items = append(n.items, item)
			added++
		}
	}
	return added, nil
}

func (n *notificationsStub) Due(_ context.Context, now, notBefore time.Time, limit int) ([]domain.Notification, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []domain.Notification
	for _, item := range n.items {
		if !n.sent[item.UserID+"/"+item.Key] && !item.SendAt.After(now) && !item.SendAt.Before(notBefore) && len(out) < limit {
			out = append(out, item)
		}
	}
	return out, nil
}

func (n *notificationsStub) Claim(_ context.Context, userID, key string, _ time.Time) (bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.sent[userID+"/"+key] {
		return false, nil
	}
	n.sent[userID+"/"+key] = true
	return true, nil
}

// keys - ключи событий в очереди по порядку.
func (n *notificationsStub) keys() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	keys := make([]string, 0, len(n.items))
	for _, item := range n.items {
		keys = append(keys, item.Key)
	}
	return keys
}

// notifierStub запоминает разосланные push.
type notifierStub struct {
	mu   sync.Mutex
	sent []notificationservice.Message
	to   [][]string
}

func (n *notifierStub) NotifyUsers(_ context.Context, userIDs []string, msg notificationservice.Message) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, msg)
	n.to = append(n.to, userIDs)
	return nil
}

// studentsStub - активные студенты.
type studentsStub []string

func (s studentsStub) ActiveStudents(context.Context) ([]authdomain.ActiveStudent, error) {
	out := make([]authdomain.ActiveStudent, 0, len(s))
	for _, id := range s {
		out = append(out, authdomain.ActiveStudent{UserID: id, AcademicGroup: "ИТ25-11"})
	}
	return out, nil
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

	return NewService(accounts, newNotificationsStub(), redmine, box, NewLinkQueue(4), studentsStub{"i25s0001"},
		&notifierStub{}, testConfig())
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
