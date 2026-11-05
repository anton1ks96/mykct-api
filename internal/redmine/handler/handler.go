// Package handler публикует HTTP API модуля Redmine.
package handler

import (
	"net/http"

	"github.com/anton1ks96/mykct-api/internal/auth/authctx"
	"github.com/anton1ks96/mykct-api/internal/platform/router/middleware"
	"github.com/anton1ks96/mykct-api/internal/redmine/service"
	"github.com/gin-gonic/gin"
)

// Лимиты по пользователю, в минуту и всплеск. Привязка паролем доходит до LDAP
// колледжа, а частые неверные пароли там блокируют учётку.
const (
	readRate   = 60
	readBurst  = 20
	writeRate  = 20
	writeBurst = 10
	linkRate   = 5
	linkBurst  = 3
)

// maxBodyBytes - предел JSON-тела: описание задачи до 65535 символов по 4 байта
// с запасом.
const maxBodyBytes = 300 << 10

// Handler обслуживает маршруты Redmine.
type Handler struct {
	service     *service.Service
	auth        gin.HandlerFunc // Middleware модуля auth, кладёт пользователя в контекст
	rateLimiter *middleware.RateLimiter
	enabled     bool // Выключенный модуль отвечает 503 на всех маршрутах
}

// NewHandler создаёт хендлер модуля Redmine с middleware аутентификации.
func NewHandler(svc *service.Service, auth gin.HandlerFunc, rateLimiter *middleware.RateLimiter, enabled bool) *Handler {
	return &Handler{service: svc, auth: auth, rateLimiter: rateLimiter, enabled: enabled}
}

// Init регистрирует маршруты модуля в группе /api/mykct/v1. Всё от имени
// пользователя из токена: его ключ Redmine берётся из привязки.
func (h *Handler) Init(v1 *gin.RouterGroup) {
	read := h.rateLimiter.Limit(readRate, readBurst)
	write := h.rateLimiter.Limit(writeRate, writeBurst)
	link := h.rateLimiter.Limit(linkRate, linkBurst)

	redmine := v1.Group("/redmine", middleware.FeatureGate(h.enabled, "Redmine временно отключён"), h.auth)
	{
		redmine.GET("/account", read, h.getAccount)
		redmine.POST("/account", link, h.linkAccount)
		redmine.DELETE("/account", write, h.unlinkAccount)
	}
}

// getAccount отдаёт состояние привязки.
func (h *Handler) getAccount(c *gin.Context) {
	account, err := h.service.Account(c.Request.Context(), authctx.MustFrom(c).ID)
	if err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, toAccountResponse(account))
}

// linkAccount привязывает Redmine паролем.
func (h *Handler) linkAccount(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes)

	var req linkRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		abortWithValidationError(c, &req, err)
		return
	}

	account, err := h.service.LinkWithPassword(c.Request.Context(), authctx.MustFrom(c).ID, req.Password)
	if err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, toAccountResponse(account))
}

// unlinkAccount удаляет привязку; повтор - тоже 204.
func (h *Handler) unlinkAccount(c *gin.Context) {
	if err := h.service.Unlink(c.Request.Context(), authctx.MustFrom(c).ID); err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}
