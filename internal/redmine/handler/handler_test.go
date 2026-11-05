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
func (noAccounts) Delete(context.Context, string) error                      { return nil }
func (noAccounts) MarkInvalid(context.Context, string, []byte) error         { return nil }
func (noAccounts) Touch(context.Context, string, time.Time, time.Time) error { return nil }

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
	svc := service.NewService(noAccounts{}, redmineErr{err: redmineErrValue}, box, service.NewLinkQueue(1), cfg)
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
