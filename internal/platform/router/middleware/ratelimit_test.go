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
