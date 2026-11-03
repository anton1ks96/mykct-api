package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/gin-gonic/gin"
)

func TestLimitKeysByIdentityAndRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rl := NewRateLimiter(config.RateLimitConfig{Enabled: true, IPRate: 1000, IPBurst: 1000, WindowSeconds: 60})
	defer rl.Close()

	r := gin.New()
	r.GET("/items/:id", func(c *gin.Context) {
		if user := c.Query("user"); user != "" {
			SetIdentity(c, "user:"+user)
		}
	}, rl.Limit(1, 1), func(c *gin.Context) { c.Status(http.StatusOK) })

	for _, tc := range []struct {
		path   string
		status int
	}{
		{path: "/items/1?user=a", status: http.StatusOK},
		// Бакет общий на шаблон маршрута, а не на каждый id
		{path: "/items/2?user=a", status: http.StatusTooManyRequests},
		// Другой пользователь с того же IP лимит не делит
		{path: "/items/1?user=b", status: http.StatusOK},
		// Без идентичности ключ - IP
		{path: "/items/1", status: http.StatusOK},
		{path: "/items/2", status: http.StatusTooManyRequests},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))

		if w.Code != tc.status {
			t.Fatalf("%s: status %d, want %d", tc.path, w.Code, tc.status)
		}
	}
}

// TestLimitSeparatesMethods - GET и POST одного шаблона маршрута не делят бакет.
func TestLimitSeparatesMethods(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rl := NewRateLimiter(config.RateLimitConfig{Enabled: true, IPRate: 1000, IPBurst: 1000, WindowSeconds: 60})
	defer rl.Close()

	r := gin.New()
	ok := func(c *gin.Context) { c.Status(http.StatusOK) }
	r.GET("/items/:id", rl.Limit(1, 1), ok)
	r.POST("/items/:id", rl.Limit(1, 1), ok)

	for _, tc := range []struct {
		method string
		status int
	}{
		{method: http.MethodGet, status: http.StatusOK},
		{method: http.MethodPost, status: http.StatusOK},
		{method: http.MethodPost, status: http.StatusTooManyRequests},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, "/items/1", nil))

		if w.Code != tc.status {
			t.Fatalf("%s: status %d, want %d", tc.method, w.Code, tc.status)
		}
	}
}

// TestRetryAfterRoundsUp - до следующего токена чуть меньше минуты, ответ - 60, а не 59.
func TestRetryAfterRoundsUp(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rl := NewRateLimiter(config.RateLimitConfig{Enabled: true, IPRate: 1000, IPBurst: 1000, WindowSeconds: 60})
	defer rl.Close()

	r := gin.New()
	r.GET("/items", rl.Limit(1, 1), func(c *gin.Context) { c.Status(http.StatusOK) })

	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/items", nil))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/items", nil))

	if got := w.Header().Get("Retry-After"); w.Code != http.StatusTooManyRequests || got != "60" {
		t.Fatalf("status %d, Retry-After %q, want 429 and 60", w.Code, got)
	}
}
