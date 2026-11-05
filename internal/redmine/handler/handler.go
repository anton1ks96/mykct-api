// Package handler публикует HTTP API модуля Redmine.
package handler

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/anton1ks96/mykct-api/internal/auth/authctx"
	"github.com/anton1ks96/mykct-api/internal/platform/router/middleware"
	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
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
		redmine.GET("/projects", read, h.listProjects)
		redmine.GET("/projects/:id", read, h.getProject)
		redmine.GET("/issues", read, h.listIssues)
		redmine.GET("/issues/:id", read, h.getIssue)
		redmine.POST("/issues", write, h.createIssue)
		redmine.PATCH("/issues/:id", write, h.updateIssue)
	}
}

// createIssue создаёт задачу.
func (h *Handler) createIssue(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes)

	var req createIssueRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		abortWithValidationError(c, &req, err)
		return
	}
	if strings.TrimSpace(req.Subject) == "" {
		abortWithFieldError(c, "subject", "Тема пустая")
		return
	}
	c.Set(projectKey, strconv.FormatInt(req.ProjectID, 10))

	card, err := h.service.CreateIssue(c.Request.Context(), authctx.MustFrom(c).ID, service.CreateIssueInput{
		ProjectID:    req.ProjectID,
		TrackerID:    req.TrackerID,
		Subject:      req.Subject,
		Description:  req.Description,
		AssignedToID: req.AssignedToID,
		DueDate:      req.DueDate,
	})
	if err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	c.JSON(http.StatusCreated, toIssueCardResponse(card))
}

// updateIssue меняет статус, описание, исполнителя и/или пишет комментарий.
func (h *Handler) updateIssue(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		h.abortWithDomainError(c, domain.ErrIssueNotFound)
		return
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes)

	var req updateIssueRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		abortWithValidationError(c, &req, err)
		return
	}

	result, err := h.service.UpdateIssue(c.Request.Context(), authctx.MustFrom(c).ID, id, service.UpdateIssueInput{
		StatusID:     req.StatusID,
		Description:  req.Description,
		AssignedToID: req.AssignedToID,
		Notes:        req.Notes,
	})
	if err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	resp := updateIssueResponse{NotApplied: result.NotApplied}
	if result.Card != nil {
		card := toIssueCardResponse(result.Card)
		resp.Issue = &card
	}

	c.JSON(http.StatusOK, resp)
}

// listProjects отдаёт проекты, где пользователь участник.
func (h *Handler) listProjects(c *gin.Context) {
	projects, err := h.service.Projects(c.Request.Context(), authctx.MustFrom(c).ID)
	if err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	resp := projectsResponse{Projects: make([]refResponse, 0, len(projects))}
	for _, p := range projects {
		resp.Projects = append(resp.Projects, toRef(p))
	}

	c.JSON(http.StatusOK, resp)
}

// getProject отдаёт трекеры и участников проекта.
func (h *Handler) getProject(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		h.abortWithDomainError(c, domain.ErrProjectNotFound)
		return
	}

	project, err := h.service.Project(c.Request.Context(), authctx.MustFrom(c).ID, id)
	if err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, toProjectResponse(project))
}

// listIssues отдаёт страницу задач.
func (h *Handler) listIssues(c *gin.Context) {
	var req listIssuesRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		abortWithValidationError(c, &req, err)
		return
	}

	list, err := h.service.Issues(c.Request.Context(), authctx.MustFrom(c).ID, service.ListIssuesInput{
		Scope:     req.Scope,
		Status:    req.Status,
		ProjectID: req.ProjectID,
		Offset:    req.Offset,
		Limit:     req.Limit,
	})
	if err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	resp := issuesResponse{Issues: make([]issueResponse, 0, len(list.Issues)), Total: list.Total, HasMore: list.HasMore}
	for i := range list.Issues {
		resp.Issues = append(resp.Issues, toIssueResponse(&list.Issues[i]))
	}

	c.JSON(http.StatusOK, resp)
}

// getIssue отдаёт карточку задачи.
func (h *Handler) getIssue(c *gin.Context) {
	id, ok := idParam(c)
	if !ok {
		h.abortWithDomainError(c, domain.ErrIssueNotFound)
		return
	}

	card, err := h.service.Issue(c.Request.Context(), authctx.MustFrom(c).ID, id)
	if err != nil {
		h.abortWithDomainError(c, err)
		return
	}

	c.JSON(http.StatusOK, toIssueCardResponse(card))
}

// idParam разбирает id из пути. Кривой id - просто несуществующий объект.
func idParam(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	return id, err == nil && id > 0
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
