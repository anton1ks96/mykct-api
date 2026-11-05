// Package handler публикует HTTP API модуля аутентификации.
package handler

import (
	"errors"
	"io"
	"net/http"

	"github.com/anton1ks96/mykct-api/internal/auth/service"
	"github.com/anton1ks96/mykct-api/internal/platform/router/middleware"
	"github.com/gin-gonic/gin"
)

// refreshCookie - HttpOnly-кука веб-клиента с refresh-токеном.
const refreshCookie = "mykct_refresh"

// Handler обслуживает маршруты аутентификации.
type Handler struct {
	service     *service.Service
	rateLimiter *middleware.RateLimiter
	cookiePath  string // Путь группы /auth: в остальные запросы кука не уходит
}

// NewHandler создаёт хендлер модуля аутентификации.
func NewHandler(svc *service.Service, rateLimiter *middleware.RateLimiter) *Handler {
	return &Handler{service: svc, rateLimiter: rateLimiter}
}

// Init регистрирует маршруты модуля в группе /api/mykct/v1.
func (h *Handler) Init(v1 *gin.RouterGroup) {
	auth := v1.Group("/auth")
	h.cookiePath = auth.BasePath()
	{
		// Подбор пароля упирается в отдельный лимит, более жёсткий, чем общий
		auth.POST("/signin", h.rateLimiter.Limit(5, 10), h.signIn)
		auth.POST("/signout", h.signOut)
		auth.POST("/refresh", h.refreshToken)
		auth.POST("/access", h.getAccessToken)
	}
}

// signIn проверяет учётные данные и выдаёт пару токенов.
func (h *Handler) signIn(c *gin.Context) {
	var req signInRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		abortWithValidationError(c, err)
		return
	}

	out, err := h.service.SignIn(c.Request.Context(), service.SignInInput{
		UserID:   req.Username,
		Password: req.Password,
	})
	if err != nil {
		abortWithDomainError(c, err)
		return
	}

	resp := signInResponse{
		AccessToken:      out.AccessToken,
		RefreshToken:     out.RefreshToken,
		AccessExpiresIn:  int(out.AccessExpiresIn.Seconds()),
		RefreshExpiresIn: int(out.RefreshExpiresIn.Seconds()),
		User:             newUserInfo(out.User),
	}

	// Кука - только на JSON: форма text/plain с чужого сайта не должна оставить
	// в браузере вход в чужой аккаунт
	if req.Cookie && c.ContentType() == "application/json" {
		maxAge := 0 // До закрытия браузера
		if req.Remember {
			maxAge = resp.RefreshExpiresIn
		}
		h.setRefreshCookie(c, out.RefreshToken, maxAge)
		resp.RefreshToken = ""
	}

	c.JSON(http.StatusOK, resp)
}

// signOut отзывает refresh-сессию и стирает куку веб-клиента.
func (h *Handler) signOut(c *gin.Context) {
	token, ok := h.sessionToken(c)
	if !ok {
		return
	}

	// Куку стираем до отзыва: при сбое базы браузер всё равно забудет сессию,
	// а оставшаяся строка истечёт по сроку
	if _, err := c.Cookie(refreshCookie); err == nil {
		h.setRefreshCookie(c, "", -1)
	}

	if err := h.service.SignOut(c.Request.Context(), token); err != nil {
		abortWithDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, signOutResponse{Message: "Вы вышли из аккаунта"})
}

// refreshToken обменивает refresh-токен на новый, продлевая сессию.
func (h *Handler) refreshToken(c *gin.Context) {
	var req refreshTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		abortWithValidationError(c, err)
		return
	}

	out, err := h.service.RefreshToken(c.Request.Context(), req.RefreshToken)
	if err != nil {
		abortWithDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, refreshTokenResponse{
		RefreshToken: out.RefreshToken,
		ExpiresIn:    int(out.ExpiresIn.Seconds()),
	})
}

// getAccessToken выдаёт новый access-токен по refresh-токену.
func (h *Handler) getAccessToken(c *gin.Context) {
	token, ok := h.sessionToken(c)
	if !ok {
		return
	}

	out, err := h.service.GetAccessToken(c.Request.Context(), token)
	if err != nil {
		abortWithDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, accessTokenResponse{
		AccessToken: out.AccessToken,
		ExpiresIn:   int(out.ExpiresIn.Seconds()),
		User:        newUserInfo(out.User),
	})
}

// sessionToken берёт refresh-токен из тела, а без него - из куки веб-клиента.
// Нет нигде - отказ, как на пустое обязательное поле.
func (h *Handler) sessionToken(c *gin.Context) (string, bool) {
	var req sessionRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		abortWithValidationError(c, err)
		return "", false
	}
	if req.RefreshToken != "" {
		return req.RefreshToken, true
	}
	if token, err := c.Cookie(refreshCookie); err == nil && token != "" {
		return token, true
	}

	abortWithMissingField(c, "refresh_token")
	return "", false
}

// setRefreshCookie ставит куку с refresh-токеном: maxAge 0 - до закрытия
// браузера, -1 - стереть.
func (h *Handler) setRefreshCookie(c *gin.Context, token string, maxAge int) {
	c.SetCookieData(&http.Cookie{
		Name:     refreshCookie,
		Value:    token,
		Path:     h.cookiePath,
		MaxAge:   maxAge,
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
}
