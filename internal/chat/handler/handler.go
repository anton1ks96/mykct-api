// Package handler публикует HTTP API модуля чатов.
package handler

import (
	"encoding/base64"
	"net/http"
	"slices"
	"strconv"

	"github.com/anton1ks96/mykct-api/internal/auth/authctx"
	authdomain "github.com/anton1ks96/mykct-api/internal/auth/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/service"
	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/anton1ks96/mykct-api/internal/platform/router/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Лимиты по пользователю, в минуту и всплеск. Список грузится на старте и при
// каждом выходе приложения на передний план, история - при прокрутке.
const (
	readRate    = 60
	readBurst   = 20
	writeRate   = 30
	writeBurst  = 10
	streamRate  = 10
	streamBurst = 5
	uploadRate  = 20
	uploadBurst = 10
)

// maxBodyBytes - предел JSON-тела запроса: текст сообщения в 4096 символов
// занимает до 16 КБ, остальное с большим запасом.
const maxBodyBytes = 64 << 10

// Handler обслуживает маршруты чатов.
type Handler struct {
	service          *service.Service
	auth             gin.HandlerFunc // Middleware модуля auth, кладёт пользователя в контекст
	rateLimiter      *middleware.RateLimiter
	enabled          bool  // Выключенные чаты отвечают 503 на всех маршрутах
	messageMaxLength int   // Для текста ошибки о длинном сообщении
	maxFileBytes     int64 // Для текста ошибки о большом файле
	streamOpts       StreamOptions
}

// NewHandler создаёт хендлер модуля чатов с middleware аутентификации.
func NewHandler(
	svc *service.Service,
	auth gin.HandlerFunc,
	rateLimiter *middleware.RateLimiter,
	cfg config.ChatConfig,
	stream StreamOptions,
) *Handler {
	return &Handler{
		service:          svc,
		auth:             auth,
		rateLimiter:      rateLimiter,
		enabled:          cfg.Enabled,
		messageMaxLength: cfg.MessageMaxLength,
		maxFileBytes:     cfg.MaxFileBytes,
		streamOpts:       stream,
	}
}

// Init регистрирует маршруты модуля в группе /api/mykct/v1. Чаты личные:
// пользователь и его группы берутся только из токена.
func (h *Handler) Init(v1 *gin.RouterGroup) {
	read := h.rateLimiter.Limit(readRate, readBurst)
	write := h.rateLimiter.Limit(writeRate, writeBurst)

	chats := v1.Group("/chats", middleware.FeatureGate(h.enabled, "Чаты временно отключены"), h.auth)
	{
		chats.GET("", read, h.listChats)
		chats.GET("/stream", h.rateLimiter.Limit(streamRate, streamBurst), h.stream)
		chats.GET("/:id/messages", read, h.listMessages)
		chats.POST("/:id/messages", write, h.sendMessage)
		chats.DELETE("/:id/messages/:seq", write, h.deleteMessage)
		chats.POST("/:id/attachments", h.rateLimiter.Limit(uploadRate, uploadBurst), h.createAttachment)
		chats.POST("/:id/read", read, h.markRead)
		chats.GET("/:id/members", read, h.listMembers)
	}
}

// listChats отдаёт чаты пользователя, сверив их состав со снимком групп.
func (h *Handler) listChats(c *gin.Context) {
	chats, err := h.service.ListChats(c.Request.Context(), viewer(c))
	if err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, newChatsResponse(chats))
}

// listMessages отдаёт страницу истории чата.
func (h *Handler) listMessages(c *gin.Context) {
	chatID, ok := chatIDParam(c)
	if !ok {
		h.abortWithDomainError(c, domain.ErrChatNotFound)
		return
	}

	// Границы разбираются руками: биндинг не отличает after_seq=0 от пропуска и
	// не называет поле, которое не разобралось
	before, ok := queryInt(c, "before_seq")
	if !ok {
		return
	}
	after, ok := queryInt(c, "after_seq")
	if !ok {
		return
	}
	limit, ok := queryInt(c, "limit")
	if !ok {
		return
	}
	switch {
	case before != nil && *before < 1:
		abortWithFieldError(c, "before_seq", "Не меньше 1")
		return
	case after != nil && *after < 0:
		abortWithFieldError(c, "after_seq", "Не меньше 0")
		return
	case before != nil && after != nil:
		abortWithFieldError(c, "after_seq", "Нельзя вместе с before_seq")
		return
	case limit != nil && (*limit < 1 || *limit > 100):
		abortWithFieldError(c, "limit", "От 1 до 100")
		return
	}

	q := domain.MessageQuery{AfterSeq: after}
	if before != nil {
		q.BeforeSeq = *before
	}
	if limit != nil {
		q.Limit = int(*limit)
	}

	page, err := h.service.ListMessages(c.Request.Context(), viewer(c), chatID, q)
	if err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, newMessagesResponse(page))
}

// sendMessage добавляет сообщение в чат; повтор с тем же client_id отдаёт его же.
func (h *Handler) sendMessage(c *gin.Context) {
	chatID, ok := chatIDParam(c)
	if !ok {
		h.abortWithDomainError(c, domain.ErrChatNotFound)
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes)

	var req sendMessageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		abortWithValidationError(c, &req, err)
		return
	}
	clientID, err := uuid.Parse(req.ClientID)
	if err != nil {
		abortWithFieldError(c, "client_id", "Ожидается UUID")
		return
	}
	attachmentIDs, ok := parseAttachmentIDs(req.AttachmentIDs)
	if !ok {
		abortWithFieldError(c, "attachment_ids", "Ожидаются UUID без повторов")
		return
	}

	msg, err := h.service.SendMessage(c.Request.Context(), viewer(c), service.SendMessageInput{
		ChatID:        chatID,
		ClientID:      clientID,
		Content:       req.Content,
		AttachmentIDs: attachmentIDs,
	})
	if err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, newMessageOrTombstone(msg))
}

// deleteMessage помечает сообщение удалённым; только администратор.
func (h *Handler) deleteMessage(c *gin.Context) {
	chatID, ok := chatIDParam(c)
	if !ok {
		h.abortWithDomainError(c, domain.ErrChatNotFound)
		return
	}

	seq, err := strconv.ParseInt(c.Param("seq"), 10, 64)
	if err != nil || seq < 1 {
		h.abortWithDomainError(c, domain.ErrMessageNotFound)
		return
	}

	if err := h.service.DeleteMessage(c.Request.Context(), viewer(c), chatID, seq); err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// createAttachment заводит вложение и отдаёт форму загрузки в хранилище.
func (h *Handler) createAttachment(c *gin.Context) {
	chatID, ok := chatIDParam(c)
	if !ok {
		h.abortWithDomainError(c, domain.ErrChatNotFound)
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes)

	var req createAttachmentRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		abortWithValidationError(c, &req, err)
		return
	}
	thumb, err := base64.StdEncoding.DecodeString(req.Thumb)
	if err != nil {
		abortWithFieldError(c, "thumb", "Ожидается base64")
		return
	}

	upload, err := h.service.CreateAttachment(c.Request.Context(), viewer(c), service.CreateAttachmentInput{
		ChatID:     chatID,
		Name:       req.Name,
		Size:       req.Size,
		Width:      req.Width,
		Height:     req.Height,
		DurationMS: req.DurationMS,
		Thumb:      thumb,
	})
	if err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, newAttachmentCreatedResponse(upload))
}

// markRead отмечает чат прочитанным до seq.
func (h *Handler) markRead(c *gin.Context) {
	chatID, ok := chatIDParam(c)
	if !ok {
		h.abortWithDomainError(c, domain.ErrChatNotFound)
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes)

	var req readRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		abortWithValidationError(c, &req, err)
		return
	}

	if err := h.service.MarkRead(c.Request.Context(), viewer(c), chatID, req.Seq); err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// listMembers отдаёт участников чата.
func (h *Handler) listMembers(c *gin.Context) {
	chatID, ok := chatIDParam(c)
	if !ok {
		h.abortWithDomainError(c, domain.ErrChatNotFound)
		return
	}

	members, err := h.service.ListMembers(c.Request.Context(), viewer(c), chatID)
	if err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, newMembersResponse(members))
}

// queryInt разбирает необязательное целое из query: nil - параметра нет, false -
// ответ об ошибке уже отдан.
func queryInt(c *gin.Context, name string) (*int64, bool) {
	raw, ok := c.GetQuery(name)
	if !ok {
		return nil, true
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		abortWithFieldError(c, name, "Ожидается целое число")
		return nil, false
	}
	return &n, true
}

// parseAttachmentIDs разбирает id вложений в любом регистре; повтор - ошибка.
func parseAttachmentIDs(raw []string) ([]uuid.UUID, bool) {
	ids := make([]uuid.UUID, 0, len(raw))
	for _, s := range raw {
		id, err := uuid.Parse(s)
		if err != nil || slices.Contains(ids, id) {
			return nil, false
		}
		ids = append(ids, id)
	}
	return ids, true
}

// chatIDParam разбирает id чата из пути. Кривой id - просто несуществующий чат.
func chatIDParam(c *gin.Context) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param("id"))
	return id, err == nil
}

// viewer переводит профиль из токена в пользователя сервиса чатов.
func viewer(c *gin.Context) *service.Viewer {
	user := authctx.MustFrom(c)

	return &service.Viewer{
		ID:             user.ID,
		Name:           user.Username,
		Role:           user.Role,
		Admin:          user.Role == authdomain.RoleAdmin,
		Staff:          user.Role == authdomain.RoleAdmin || user.Role == authdomain.RoleTeacher,
		Student:        user.Role == authdomain.RoleStudent,
		AcademicGroup:  user.AcademicGroup,
		Profile:        user.Profile,
		EnglishGroup:   user.EnglishGroup,
		GroupsAt:       user.GroupsAt,
		TokenExpiresAt: user.ExpiresAt,
	}
}
