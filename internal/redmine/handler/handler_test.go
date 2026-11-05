package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/auth/authctx"
	authdomain "github.com/anton1ks96/mykct-api/internal/auth/domain"
	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/anton1ks96/mykct-api/internal/platform/httpapi"
	"github.com/anton1ks96/mykct-api/internal/platform/router/middleware"
	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/internal/redmine/service"
	"github.com/anton1ks96/mykct-api/pkg/sealbox"
	"github.com/gin-gonic/gin"
)

// noAccounts - привязок нет ни у кого.
type noAccounts struct{}

func (noAccounts) Upsert(context.Context, *domain.Account) error { return nil }
func (noAccounts) Get(context.Context, string) (*domain.Account, error) {
	return nil, domain.ErrNotLinked
}
func (noAccounts) Delete(context.Context, string) error                         { return nil }
func (noAccounts) MarkInvalid(context.Context, string, []byte) error            { return nil }
func (noAccounts) Touch(context.Context, string, time.Time, time.Time) error    { return nil }
func (noAccounts) Pollable(context.Context, []string) ([]domain.Account, error) { return nil, nil }
func (noAccounts) MarkDueChecked(context.Context, string, string) error         { return nil }
func (noAccounts) AdvanceCursor(context.Context, string, time.Time) error       { return nil }

// redmineErr - Redmine, который на любой запрос отвечает err.
type redmineErr struct{ err error }

func (r redmineErr) CurrentUserByPassword(context.Context, string, string) (*domain.User, time.Time, error) {
	return nil, time.Time{}, r.err
}
func (r redmineErr) CurrentUser(context.Context, string, bool) (*domain.User, time.Time, error) {
	return nil, time.Time{}, r.err
}
func (r redmineErr) Issues(context.Context, string, domain.IssueQuery) (*domain.IssuePage, error) {
	return nil, r.err
}
func (r redmineErr) Issue(context.Context, string, int64) (*domain.Issue, error) { return nil, r.err }
func (r redmineErr) IssueJournals(context.Context, string, int64) (*domain.Issue, error) {
	return nil, r.err
}
func (r redmineErr) CreateIssue(context.Context, string, domain.NewIssue) (int64, error) {
	return 0, r.err
}
func (r redmineErr) UpdateIssue(context.Context, string, int64, domain.IssueUpdate) error {
	return r.err
}
func (r redmineErr) Project(context.Context, string, int64) (*domain.Project, error) {
	return nil, r.err
}
func (r redmineErr) Statuses(context.Context, string) ([]domain.Status, error) { return nil, r.err }

// apiEngine собирает маршруты Redmine для студента без привязки.
func apiEngine(t *testing.T, enabled bool, redmineErrValue error) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	box, err := sealbox.New(bytes.Repeat([]byte{1}, sealbox.KeySize))
	if err != nil {
		t.Fatalf("sealbox.New() returned error: %v", err)
	}
	cfg := config.RedmineConfig{Enabled: enabled, AccountTTL: time.Hour}
	svc := service.NewService(noAccounts{}, nil, redmineErr{err: redmineErrValue}, box, service.NewLinkQueue(1), nil, nil, cfg)
	auth := func(c *gin.Context) {
		authctx.Set(c, &authdomain.UserExtended{ID: "i25s0001", Username: "Студент", Role: authdomain.RoleStudent})
	}
	h := NewHandler(svc, auth, middleware.NewRateLimiter(config.RateLimitConfig{}), enabled)

	engine := gin.New()
	h.Init(engine.Group("/api/mykct/v1"))

	return engine
}

// serve выполняет запрос и возвращает код и тело.
func serve(t *testing.T, engine *gin.Engine, method, path, body string) (int, []byte) {
	t.Helper()

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	return w.Code, w.Body.Bytes()
}

// apiError разбирает тело ошибки.
func apiError(t *testing.T, body []byte) httpapi.APIError {
	t.Helper()

	var apiErr httpapi.APIError
	if err := json.Unmarshal(body, &apiErr); err != nil {
		t.Fatalf("error body %q: %v", body, err)
	}
	return apiErr
}

// TestAccountRoutes - привязка: выключенный модуль, валидация, отказ Redmine.
func TestAccountRoutes(t *testing.T) {
	const account = "/api/mykct/v1/redmine/account"

	for _, tc := range []struct {
		name       string
		enabled    bool
		redmineErr error
		method     string
		body       string
		status     int
		code       string
		field      string
	}{
		{"выключен", false, nil, http.MethodGet, "", 503, httpapi.CodeFeatureDisabled, ""},
		{"нет пароля", true, nil, http.MethodPost, `{}`, 400, httpapi.CodeValidationError, "password"},
		{"пароль не подошёл", true, domain.ErrUnauthorized, http.MethodPost, `{"password":"wrong1"}`, 403, CodeInvalidCredentials, ""},
		{"Redmine не отвечает", true, domain.ErrUnavailable, http.MethodPost, `{"password":"secret1"}`, 503, CodeUnavailable, ""},
		{"учётке нужно сменить пароль", true, domain.ErrForbidden, http.MethodPost, `{"password":"secret1"}`, 403, CodeForbidden, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body := serve(t, apiEngine(t, tc.enabled, tc.redmineErr), tc.method, account, tc.body)
			if status != tc.status {
				t.Fatalf("status = %d, want %d: %s", status, tc.status, body)
			}
			apiErr := apiError(t, body)
			if apiErr.Code != tc.code {
				t.Errorf("code = %s, want %s", apiErr.Code, tc.code)
			}
			if tc.field != "" && apiErr.Details[tc.field] == "" {
				t.Errorf("details %v miss %s", apiErr.Details, tc.field)
			}
		})
	}
}

// TestAccountNotLinked - без привязки состояние - linked: false, а не ошибка.
func TestAccountNotLinked(t *testing.T) {
	status, body := serve(t, apiEngine(t, true, nil), http.MethodGet, "/api/mykct/v1/redmine/account", "")
	if status != http.StatusOK || string(body) != `{"linked":false,"redmine_user":null}` {
		t.Errorf("GET account = %d %s", status, body)
	}

	status, _ = serve(t, apiEngine(t, true, nil), http.MethodDelete, "/api/mykct/v1/redmine/account", "")
	if status != http.StatusNoContent {
		t.Errorf("DELETE account = %d, want 204", status)
	}
}

// fakeKey - заведомо ненастоящий ключ API.
const fakeKey = "0123456789abcdef0123456789abcdef01234567"

// linkedAccounts - у студента одна свежая привязка.
type linkedAccounts struct {
	noAccounts
	account domain.Account
}

func (a linkedAccounts) Get(context.Context, string) (*domain.Account, error) {
	account := a.account
	return &account, nil
}

// cardRedmine - Redmine с одной задачей 9962; остальное - Redmine недоступен.
type cardRedmine struct {
	redmineErr
}

func (cardRedmine) Issue(_ context.Context, key string, id int64) (*domain.Issue, error) {
	if key != fakeKey {
		return nil, domain.ErrUnauthorized
	}
	if id != 9962 {
		return nil, domain.ErrNotFound
	}
	at := time.Date(2026, 11, 5, 5, 17, 50, 0, time.UTC)
	return &domain.Issue{
		ID: 9962, Project: domain.Ref{ID: 593, Name: "Учебный проект"}, Tracker: domain.Ref{ID: 1, Name: "Main"},
		Status: domain.Status{ID: 3, Name: "Review"}, Priority: domain.Ref{ID: 6, Name: "Средний"},
		Subject: "Сверстать главную", Author: domain.Ref{ID: 479, Name: "Иванов Иван"},
		DueDate: "2026-11-06", DoneRatio: 50, CreatedOn: at, UpdatedOn: at,
		Journals: []domain.Journal{{ID: 1, User: domain.Ref{ID: 12, Name: "Петрова Анна"}, Notes: "Поправьте", CreatedOn: at}},
	}, nil
}

func (cardRedmine) Statuses(context.Context, string) ([]domain.Status, error) {
	return []domain.Status{{ID: 3, Name: "Review"}}, nil
}

// linkedEngine собирает маршруты для студента с привязкой к redmine.
func linkedEngine(t *testing.T, redmine cardRedmine) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	box, err := sealbox.New(bytes.Repeat([]byte{1}, sealbox.KeySize))
	if err != nil {
		t.Fatalf("sealbox.New() returned error: %v", err)
	}
	sealed, err := box.Seal([]byte(fakeKey), "i25s0001")
	if err != nil {
		t.Fatalf("Seal() returned error: %v", err)
	}
	accounts := linkedAccounts{account: domain.Account{UserID: "i25s0001", RedmineUserID: 282, SealedKey: sealed,
		State: domain.AccountActive, VerifiedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}}

	cfg := config.RedmineConfig{Enabled: true, URL: "https://pm.example", AccountTTL: time.Hour}
	svc := service.NewService(accounts, nil, redmine, box, service.NewLinkQueue(1), nil, nil, cfg)
	auth := func(c *gin.Context) {
		authctx.Set(c, &authdomain.UserExtended{ID: "i25s0001", Username: "Студент", Role: authdomain.RoleStudent})
	}
	h := NewHandler(svc, auth, middleware.NewRateLimiter(config.RateLimitConfig{}), true)

	engine := gin.New()
	h.Init(engine.Group("/api/mykct/v1"))

	return engine
}

// TestIssueCardJSON - карточка уходит по контракту: null вместо пустых полей,
// [] вместо пустых списков.
func TestIssueCardJSON(t *testing.T) {
	status, body := serve(t, linkedEngine(t, cardRedmine{redmineErr{domain.ErrUnavailable}}),
		http.MethodGet, "/api/mykct/v1/redmine/issues/9962", "")
	if status != http.StatusOK {
		t.Fatalf("status = %d: %s", status, body)
	}

	var card map[string]any
	if err := json.Unmarshal(body, &card); err != nil {
		t.Fatalf("failed to decode card: %v", err)
	}
	checks := map[string]any{
		"id": float64(9962), "subject": "Сверстать главную", "assigned_to": nil, "start_date": nil,
		"due_date": "2026-11-06", "done_ratio": float64(50), "updated_at": "2026-11-05T05:17:50Z",
		"web_url": "https://pm.example/issues/9962", "description": "",
	}
	for key, want := range checks {
		if card[key] != want {
			t.Errorf("%s = %#v, want %#v", key, card[key], want)
		}
	}
	if _, ok := card["overdue"].(bool); !ok {
		t.Errorf("overdue = %#v, want a bool", card["overdue"])
	}
	for _, key := range []string{"allowed_statuses", "attachments"} {
		if list, ok := card[key].([]any); !ok || len(list) != 0 {
			t.Errorf("%s = %#v, want []", key, card[key])
		}
	}
	comments, _ := card["comments"].([]any)
	if len(comments) != 1 || comments[0].(map[string]any)["status_change"] != nil {
		t.Errorf("unexpected comments %#v", card["comments"])
	}
}

// TestIssueRoutesErrors - кривые параметры и отказы Redmine по задачам.
func TestIssueRoutesErrors(t *testing.T) {
	linked := linkedEngine(t, cardRedmine{redmineErr{domain.ErrUnavailable}})

	for _, tc := range []struct {
		name   string
		engine *gin.Engine
		path   string
		status int
		code   string
		field  string
		text   string
	}{
		{"нет привязки", apiEngine(t, true, nil), "/api/mykct/v1/redmine/issues", 403, CodeNotLinked, "", ""},
		{"неизвестная область", linked, "/api/mykct/v1/redmine/issues?scope=mine", 400, httpapi.CodeValidationError, "scope", ""},
		{"страница больше 100", linked, "/api/mykct/v1/redmine/issues?limit=500", 400, httpapi.CodeValidationError, "limit", ""},
		{"кривой id", linked, "/api/mykct/v1/redmine/issues/abc", 404, CodeIssueNotFound, "", "#abc"},
		{"чужая задача", linked, "/api/mykct/v1/redmine/issues/1", 404, CodeIssueNotFound, "", "#1"},
		{"Redmine не отвечает", linked, "/api/mykct/v1/redmine/issues", 503, CodeUnavailable, "", ""},
		{"кривой проект", linked, "/api/mykct/v1/redmine/projects/0", 404, CodeProjectNotFound, "", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body := serve(t, tc.engine, http.MethodGet, tc.path, "")
			if status != tc.status {
				t.Fatalf("status = %d, want %d: %s", status, tc.status, body)
			}
			apiErr := apiError(t, body)
			if apiErr.Code != tc.code || !strings.Contains(apiErr.Message, tc.text) {
				t.Errorf("error = %+v, want code %s with %q", apiErr, tc.code, tc.text)
			}
			if tc.field != "" && apiErr.Details[tc.field] == "" {
				t.Errorf("details %v miss %s", apiErr.Details, tc.field)
			}
		})
	}
}

// TestWriteRoutesValidation - создание и изменение отсекают негодное до Redmine.
func TestWriteRoutesValidation(t *testing.T) {
	linked := linkedEngine(t, cardRedmine{redmineErr{domain.ErrNotFound}})

	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
		status int
		code   string
		field  string
		text   string
	}{
		{"тема из пробелов", http.MethodPost, "/api/mykct/v1/redmine/issues", `{"project_id":593,"subject":"   "}`,
			400, httpapi.CodeValidationError, "subject", ""},
		{"нет проекта", http.MethodPost, "/api/mykct/v1/redmine/issues", `{"subject":"Тема"}`,
			400, httpapi.CodeValidationError, "project_id", ""},
		{"кривой срок", http.MethodPost, "/api/mykct/v1/redmine/issues", `{"project_id":593,"subject":"Тема","due_date":"20.11.2026"}`,
			400, httpapi.CodeValidationError, "due_date", ""},
		{"проект не найден", http.MethodPost, "/api/mykct/v1/redmine/issues", `{"project_id":777,"subject":"Тема"}`,
			404, CodeProjectNotFound, "", "777"},
		{"нечего менять", http.MethodPatch, "/api/mykct/v1/redmine/issues/9962", `{"notes":"  "}`,
			400, httpapi.CodeValidationError, "", ""},
		{"статус 0", http.MethodPatch, "/api/mykct/v1/redmine/issues/9962", `{"status_id":0}`,
			400, httpapi.CodeValidationError, "status_id", ""},
		{"статус строкой", http.MethodPatch, "/api/mykct/v1/redmine/issues/9962", `{"status_id":"3"}`,
			400, httpapi.CodeValidationError, "status_id", ""},
		{"задача не найдена", http.MethodPatch, "/api/mykct/v1/redmine/issues/1", `{"notes":"Готово"}`,
			404, CodeIssueNotFound, "", "#1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body := serve(t, linked, tc.method, tc.path, tc.body)
			if status != tc.status {
				t.Fatalf("status = %d, want %d: %s", status, tc.status, body)
			}
			apiErr := apiError(t, body)
			if apiErr.Code != tc.code || !strings.Contains(apiErr.Message, tc.text) {
				t.Errorf("error = %+v, want code %s with %q", apiErr, tc.code, tc.text)
			}
			if tc.field != "" && apiErr.Details[tc.field] == "" {
				t.Errorf("details %v miss %s", apiErr.Details, tc.field)
			}
		})
	}
}

// TestWriteUnavailableMessage - 503 на запись предупреждает, что изменения могли
// сохраниться; на чтение - обычный текст. Фильтр по чужому проекту - 404 с id.
func TestWriteUnavailableMessage(t *testing.T) {
	unavailable := linkedEngine(t, cardRedmine{redmineErr{domain.ErrUnavailable}})
	notFound := linkedEngine(t, cardRedmine{redmineErr{domain.ErrNotFound}})

	for _, tc := range []struct {
		name   string
		engine *gin.Engine
		method string
		path   string
		body   string
		status int
		code   string
		text   string
	}{
		{"создание", unavailable, http.MethodPost, "/api/mykct/v1/redmine/issues", `{"project_id":593,"subject":"Тема"}`,
			503, CodeUnavailable, "могли сохраниться"},
		{"изменение", unavailable, http.MethodPatch, "/api/mykct/v1/redmine/issues/9962", `{"notes":"Готово"}`,
			503, CodeUnavailable, "могли сохраниться"},
		{"чтение", unavailable, http.MethodGet, "/api/mykct/v1/redmine/issues", "", 503, CodeUnavailable, "не отвечает"},
		{"чужой проект в фильтре", notFound, http.MethodGet, "/api/mykct/v1/redmine/issues?scope=all&project_id=777", "",
			404, CodeProjectNotFound, "777"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body := serve(t, tc.engine, tc.method, tc.path, tc.body)
			if status != tc.status {
				t.Fatalf("status = %d, want %d: %s", status, tc.status, body)
			}
			if apiErr := apiError(t, body); apiErr.Code != tc.code || !strings.Contains(apiErr.Message, tc.text) {
				t.Errorf("error = %+v, want code %s with %q", apiErr, tc.code, tc.text)
			}
		})
	}
}
