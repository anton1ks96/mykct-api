package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/auth/domain"
	"github.com/anton1ks96/mykct-api/internal/auth/service"
	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/anton1ks96/mykct-api/internal/platform/router/middleware"
	"github.com/gin-gonic/gin"
)

// sessionsStub держит refresh-сессии в памяти; revokeErr - сбой базы при выходе.
type sessionsStub struct {
	byHash    map[string]*domain.RefreshSession
	revokeErr error
}

func (s *sessionsStub) Save(_ context.Context, session *domain.RefreshSession) error {
	s.byHash[session.TokenHash] = session
	return nil
}

func (s *sessionsStub) FindByTokenHash(_ context.Context, hash string) (*domain.RefreshSession, error) {
	if session, ok := s.byHash[hash]; ok {
		return session, nil
	}
	return nil, domain.ErrSessionNotFound
}

func (s *sessionsStub) Rotate(_ context.Context, oldHash, newHash string, expiresAt time.Time) (*domain.RefreshSession, error) {
	session, ok := s.byHash[oldHash]
	if !ok {
		return nil, domain.ErrSessionNotFound
	}
	delete(s.byHash, oldHash)
	session.TokenHash, session.ExpiresAt = newHash, expiresAt
	s.byHash[newHash] = session
	return session, nil
}

func (s *sessionsStub) Revoke(_ context.Context, hash string) error {
	if s.revokeErr != nil {
		return s.revokeErr
	}
	delete(s.byHash, hash)
	return nil
}

func (s *sessionsStub) RevokeAllByUser(context.Context, string) error { return nil }

func (s *sessionsStub) ActiveAcademicGroups(context.Context) ([]string, error) { return nil, nil }

func (s *sessionsStub) ActiveStudents(context.Context) ([]domain.ActiveStudent, error) {
	return nil, nil
}

// newTestRouter собирает маршруты auth на тестовом входе без LDAP и без лимитов.
func newTestRouter() (*gin.Engine, *sessionsStub) {
	gin.SetMode(gin.TestMode)
	sessions := &sessionsStub{byHash: map[string]*domain.RefreshSession{}}
	svc := service.NewService(nil, sessions, config.AuthConfig{
		JWTSigningKey:   "test-signing-key-0123456789abcdef",
		AccessTokenTTL:  time.Hour,
		RefreshTokenTTL: 720 * time.Hour,
		TestMode:        true,
	}, nil)

	engine := gin.New()
	NewHandler(svc, middleware.NewRateLimiter(config.RateLimitConfig{})).Init(engine.Group("/api/mykct/v1"))
	return engine, sessions
}

// post шлёт запрос на маршрут auth с телом, типом и куками.
func post(engine *gin.Engine, path, contentType, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/mykct/v1/auth"+path, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

// refreshCookieOf возвращает куку refresh-токена из ответа или nil.
func refreshCookieOf(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == refreshCookie {
			return cookie
		}
	}
	return nil
}

// decode разбирает JSON-ответ в map.
func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response is not JSON: %v: %s", err, rec.Body.String())
	}
	return body
}

const webSignIn = `{"username":"admin1","password":"secret1","cookie":true`

// TestSignInCookie - веб получает refresh-токен HttpOnly-кукой на путь /auth,
// а не в теле; без remember кука живёт до закрытия браузера.
func TestSignInCookie(t *testing.T) {
	engine, _ := newTestRouter()

	rec := post(engine, "/signin", "application/json", webSignIn+`,"remember":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("signin status = %d: %s", rec.Code, rec.Body.String())
	}
	body := decode(t, rec)
	if _, ok := body["refresh_token"]; ok || body["access_token"] == "" {
		t.Errorf("signin body = %v, want access token only", body)
	}

	cookie := refreshCookieOf(rec)
	if cookie == nil || cookie.Value == "" || !cookie.HttpOnly || !cookie.Secure ||
		cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/api/mykct/v1/auth" ||
		cookie.MaxAge != int((720*time.Hour).Seconds()) {
		t.Errorf("refresh cookie = %+v", cookie)
	}

	session := refreshCookieOf(post(engine, "/signin", "application/json", webSignIn+`}`))
	if session == nil || session.MaxAge != 0 || !session.Expires.IsZero() {
		t.Errorf("cookie without remember = %+v, want a session cookie", session)
	}
}

// TestSignInCookieNeedsJSON - форма text/plain куку не получает: токены, как у
// мобильных клиентов, только в теле.
func TestSignInCookieNeedsJSON(t *testing.T) {
	engine, _ := newTestRouter()

	rec := post(engine, "/signin", "text/plain", webSignIn+`}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("signin status = %d: %s", rec.Code, rec.Body.String())
	}
	if cookie := refreshCookieOf(rec); cookie != nil {
		t.Errorf("text/plain signin set cookie %+v", cookie)
	}
	if body := decode(t, rec); body["refresh_token"] == nil {
		t.Errorf("signin body = %v, want refresh token", body)
	}
}

// TestAccessFromCookie - access по куке с пустым телом, без куки и токена в
// теле - 400 с полем, как раньше.
func TestAccessFromCookie(t *testing.T) {
	engine, _ := newTestRouter()
	cookie := refreshCookieOf(post(engine, "/signin", "application/json", webSignIn+`}`))

	for _, body := range []string{`{}`, ``} {
		rec := post(engine, "/access", "application/json", body, cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("access(%q) with cookie status = %d: %s", body, rec.Code, rec.Body.String())
		}
		if got := decode(t, rec); got["access_token"] == "" || got["user"] == nil {
			t.Errorf("access(%q) with cookie = %v", body, got)
		}
	}

	for _, path := range []string{"/access", "/signout", "/refresh"} {
		rec := post(engine, path, "application/json", `{}`)
		details, _ := decode(t, rec)["details"].(map[string]any)
		if rec.Code != http.StatusBadRequest || details["refresh_token"] != msgFieldRequired {
			t.Errorf("%s without token = %d %s, want 400 with refresh_token", path, rec.Code, rec.Body.String())
		}
	}
}

// TestSignOutCookie - выход по куке отзывает сессию и стирает куку.
func TestSignOutCookie(t *testing.T) {
	engine, sessions := newTestRouter()
	cookie := refreshCookieOf(post(engine, "/signin", "application/json", webSignIn+`}`))

	rec := post(engine, "/signout", "application/json", `{}`, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("signout status = %d: %s", rec.Code, rec.Body.String())
	}
	if cleared := refreshCookieOf(rec); cleared == nil || cleared.MaxAge >= 0 || cleared.Path != cookie.Path {
		t.Errorf("signout cookie = %+v, want deletion", cleared)
	}
	if len(sessions.byHash) != 0 {
		t.Errorf("sessions after signout = %d, want 0", len(sessions.byHash))
	}

	if rec := post(engine, "/access", "application/json", `{}`, cookie); rec.Code != http.StatusUnauthorized {
		t.Errorf("access after signout status = %d, want 401", rec.Code)
	}
}

// TestSignOutClearsCookieOnFailure - упала база при выходе: ответ 500, но кука
// всё равно стёрта, браузер сессию не предъявит.
func TestSignOutClearsCookieOnFailure(t *testing.T) {
	engine, sessions := newTestRouter()
	cookie := refreshCookieOf(post(engine, "/signin", "application/json", webSignIn+`}`))
	sessions.revokeErr = errors.New("connection refused")

	rec := post(engine, "/signout", "application/json", `{}`, cookie)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("signout status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
	if cleared := refreshCookieOf(rec); cleared == nil || cleared.MaxAge >= 0 {
		t.Errorf("signout cookie = %+v, want deletion", cleared)
	}
}

// TestBodyTokenUnchanged - мобильные клиенты по-прежнему шлют токен в теле и
// куку не получают.
func TestBodyTokenUnchanged(t *testing.T) {
	engine, _ := newTestRouter()

	rec := post(engine, "/signin", "application/json", `{"username":"i25s0001","password":"secret1"}`)
	token, _ := decode(t, rec)["refresh_token"].(string)
	if token == "" || refreshCookieOf(rec) != nil {
		t.Fatalf("mobile signin = %s, cookie %v", rec.Body.String(), refreshCookieOf(rec))
	}

	if rec := post(engine, "/access", "application/json", `{"refresh_token":"`+token+`"}`); rec.Code != http.StatusOK {
		t.Errorf("access by body token status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := post(engine, "/signout", "application/json", `{"refresh_token":"`+token+`"}`); rec.Code != http.StatusOK ||
		refreshCookieOf(rec) != nil {
		t.Errorf("signout by body token = %d, cookie %v", rec.Code, refreshCookieOf(rec))
	}
}
