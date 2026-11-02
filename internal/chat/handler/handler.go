// Package handler публикует HTTP API модуля чатов.
package handler

import (
	"net/http"

	"github.com/anton1ks96/mykct-api/internal/auth/authctx"
	authdomain "github.com/anton1ks96/mykct-api/internal/auth/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/service"
	"github.com/anton1ks96/mykct-api/internal/platform/router/middleware"
	"github.com/gin-gonic/gin"
)

// Лимиты чтения по пользователю: список грузится на старте и при каждом выходе
// приложения на передний план, история - при прокрутке.
const (
	readRate  = 60
	readBurst = 20
)

// Handler обслуживает маршруты чатов.
type Handler struct {
	service     *service.Service
	auth        gin.HandlerFunc // Middleware модуля auth, кладёт пользователя в контекст
	rateLimiter *middleware.RateLimiter
	enabled     bool // Выключенные чаты отвечают 503 на всех маршрутах
}

// NewHandler создаёт хендлер модуля чатов с middleware аутентификации.
func NewHandler(
	svc *service.Service,
	auth gin.HandlerFunc,
	rateLimiter *middleware.RateLimiter,
	enabled bool,
) *Handler {
	return &Handler{service: svc, auth: auth, rateLimiter: rateLimiter, enabled: enabled}
}

// Init регистрирует маршруты модуля в группе /api/mykct/v1. Чаты личные:
// пользователь и его группы берутся только из токена.
func (h *Handler) Init(v1 *gin.RouterGroup) {
	chats := v1.Group("/chats", middleware.FeatureGate(h.enabled, "Чаты временно отключены"), h.auth)
	{
		chats.GET("", h.rateLimiter.Limit(readRate, readBurst), h.listChats)
	}
}

// listChats отдаёт чаты пользователя, сверив их состав со снимком групп.
func (h *Handler) listChats(c *gin.Context) {
	chats, err := h.service.ListChats(c.Request.Context(), viewer(c))
	if err != nil {
		abortWithDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, newChatsResponse(chats))
}

// viewer переводит профиль из токена в пользователя сервиса чатов.
func viewer(c *gin.Context) *service.Viewer {
	user := authctx.MustFrom(c)

	return &service.Viewer{
		ID:             user.ID,
		Name:           user.Username,
		Role:           user.Role,
		Admin:          user.Role == authdomain.RoleAdmin,
		Student:        user.Role == authdomain.RoleStudent,
		AcademicGroup:  user.AcademicGroup,
		Profile:        user.Profile,
		EnglishGroup:   user.EnglishGroup,
		GroupsAt:       user.GroupsAt,
		TokenExpiresAt: user.ExpiresAt,
	}
}
