package handler

import (
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/internal/redmine/service"
)

// linkRequest - привязка паролем Redmine.
type linkRequest struct {
	Password string `json:"password" binding:"required,max=256"`
}

// listIssuesRequest - параметры списка задач.
type listIssuesRequest struct {
	Scope     string `form:"scope" binding:"omitempty,oneof=assigned created all"`
	Status    string `form:"status" binding:"omitempty,oneof=open closed all"`
	ProjectID int64  `form:"project_id" binding:"omitempty,min=1"`
	Offset    int    `form:"offset" binding:"omitempty,min=0,max=100000"`
	Limit     int    `form:"limit" binding:"omitempty,min=1,max=100"`
}

// createIssueRequest - новая задача. Длины - в символах.
type createIssueRequest struct {
	ProjectID    int64  `json:"project_id" binding:"required,min=1"`
	TrackerID    int64  `json:"tracker_id" binding:"omitempty,min=1"`
	Subject      string `json:"subject" binding:"required,max=255"`
	Description  string `json:"description" binding:"max=65535"`
	AssignedToID int64  `json:"assigned_to_id" binding:"omitempty,min=1"`
	DueDate      string `json:"due_date" binding:"omitempty,datetime=2006-01-02"`
}

// updateIssueRequest - изменение задачи; отсутствующее поле не меняется,
// assigned_to_id 0 снимает исполнителя.
type updateIssueRequest struct {
	StatusID     *int64  `json:"status_id" binding:"omitempty,min=1"`
	Description  *string `json:"description" binding:"omitempty,max=65535"`
	AssignedToID *int64  `json:"assigned_to_id" binding:"omitempty,min=0"`
	Notes        string  `json:"notes" binding:"max=65535"`
}

// updateIssueResponse - задача после изменения и не применённые Redmine поля.
// issue - null, если Redmine не ответил на перечитывание: изменения сохранены.
type updateIssueResponse struct {
	Issue      *issueCardResponse `json:"issue"`
	NotApplied []string           `json:"not_applied"`
}

// refResponse - пользователь, проект, трекер или приоритет Redmine.
type refResponse struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// accountResponse - состояние привязки.
type accountResponse struct {
	Linked      bool         `json:"linked"`
	RedmineUser *refResponse `json:"redmine_user"`
}

// projectsResponse - проекты пользователя.
type projectsResponse struct {
	Projects []refResponse `json:"projects"`
}

// projectResponse - проект с трекерами и участниками.
type projectResponse struct {
	ID       int64         `json:"id"`
	Name     string        `json:"name"`
	Trackers []refResponse `json:"trackers"`
	Members  []refResponse `json:"members"`
}

// statusResponse - статус задачи.
type statusResponse struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	IsClosed bool   `json:"is_closed"`
}

// issueResponse - задача в списке.
type issueResponse struct {
	ID         int64          `json:"id"`
	Project    refResponse    `json:"project"`
	Tracker    refResponse    `json:"tracker"`
	Status     statusResponse `json:"status"`
	Priority   refResponse    `json:"priority"`
	Subject    string         `json:"subject"`
	Author     refResponse    `json:"author"`
	AssignedTo *refResponse   `json:"assigned_to"`
	StartDate  *string        `json:"start_date"`
	DueDate    *string        `json:"due_date"`
	Overdue    bool           `json:"overdue"`
	DoneRatio  int            `json:"done_ratio"`
	CreatedAt  string         `json:"created_at"`
	UpdatedAt  string         `json:"updated_at"`
}

// issuesResponse - страница задач.
type issuesResponse struct {
	Issues  []issueResponse `json:"issues"`
	Total   int             `json:"total"`
	HasMore bool            `json:"has_more"`
}

// issueCardResponse - карточка задачи: поля списка плюс описание и история.
type issueCardResponse struct {
	issueResponse
	Description     string               `json:"description"`
	WebURL          string               `json:"web_url"`
	AllowedStatuses []statusResponse     `json:"allowed_statuses"`
	Attachments     []attachmentResponse `json:"attachments"`
	Comments        []commentResponse    `json:"comments"`
}

// attachmentResponse - сведения о файле задачи.
type attachmentResponse struct {
	ID          int64       `json:"id"`
	Name        string      `json:"name"`
	Size        int64       `json:"size"`
	ContentType string      `json:"content_type"`
	Author      refResponse `json:"author"`
	CreatedAt   string      `json:"created_at"`
}

// commentResponse - запись истории: комментарий и/или смена статуса.
type commentResponse struct {
	ID           int64                 `json:"id"`
	User         refResponse           `json:"user"`
	Notes        string                `json:"notes"`
	Private      bool                  `json:"private"`
	StatusChange *statusChangeResponse `json:"status_change"`
	CreatedAt    string                `json:"created_at"`
}

// statusChangeResponse - смена статуса: имена прежнего и нового.
type statusChangeResponse struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// toRef переводит ссылку Redmine в ответ.
func toRef(ref domain.Ref) refResponse {
	return refResponse{ID: ref.ID, Name: ref.Name}
}

// toRefs переводит список ссылок; пустой список - [], а не null.
func toRefs(refs []domain.Ref) []refResponse {
	resp := make([]refResponse, 0, len(refs))
	for _, ref := range refs {
		resp = append(resp, toRef(ref))
	}
	return resp
}

// toStatus переводит статус в ответ.
func toStatus(s domain.Status) statusResponse {
	return statusResponse{ID: s.ID, Name: s.Name, IsClosed: s.IsClosed}
}

// toAccountResponse переводит привязку в ответ.
func toAccountResponse(account *service.AccountView) accountResponse {
	resp := accountResponse{Linked: account.Linked}
	if account.RedmineUser != nil {
		user := toRef(*account.RedmineUser)
		resp.RedmineUser = &user
	}
	return resp
}

// toProjectResponse переводит проект в ответ.
func toProjectResponse(p *domain.Project) projectResponse {
	return projectResponse{ID: p.ID, Name: p.Name, Trackers: toRefs(p.Trackers), Members: toRefs(p.Members)}
}

// toIssueResponse переводит задачу в элемент списка.
func toIssueResponse(i *domain.Issue) issueResponse {
	resp := issueResponse{
		ID:        i.ID,
		Project:   toRef(i.Project),
		Tracker:   toRef(i.Tracker),
		Status:    toStatus(i.Status),
		Priority:  toRef(i.Priority),
		Subject:   i.Subject,
		Author:    toRef(i.Author),
		StartDate: optional(i.StartDate),
		DueDate:   optional(i.DueDate),
		Overdue:   i.Overdue,
		DoneRatio: i.DoneRatio,
		CreatedAt: formatTime(i.CreatedOn),
		UpdatedAt: formatTime(i.UpdatedOn),
	}
	if i.AssignedTo != nil {
		assigned := toRef(*i.AssignedTo)
		resp.AssignedTo = &assigned
	}
	return resp
}

// toIssueCardResponse переводит карточку в ответ.
func toIssueCardResponse(card *service.IssueCard) issueCardResponse {
	i := card.Issue
	resp := issueCardResponse{
		issueResponse:   toIssueResponse(i),
		Description:     i.Description,
		WebURL:          card.WebURL,
		AllowedStatuses: make([]statusResponse, 0, len(i.AllowedStatuses)),
		Attachments:     make([]attachmentResponse, 0, len(i.Attachments)),
		Comments:        make([]commentResponse, 0, len(card.Comments)),
	}
	for _, s := range i.AllowedStatuses {
		resp.AllowedStatuses = append(resp.AllowedStatuses, toStatus(s))
	}
	for _, a := range i.Attachments {
		resp.Attachments = append(resp.Attachments, attachmentResponse{
			ID:          a.ID,
			Name:        a.Filename,
			Size:        a.Filesize,
			ContentType: a.ContentType,
			Author:      toRef(a.Author),
			CreatedAt:   formatTime(a.CreatedOn),
		})
	}
	for _, c := range card.Comments {
		comment := commentResponse{
			ID:        c.ID,
			User:      toRef(c.User),
			Notes:     c.Notes,
			Private:   c.Private,
			CreatedAt: formatTime(c.CreatedOn),
		}
		if c.StatusChanged {
			comment.StatusChange = &statusChangeResponse{From: c.StatusFrom, To: c.StatusTo}
		}
		resp.Comments = append(resp.Comments, comment)
	}
	return resp
}

// optional - пустая строка уходит null.
func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// formatTime - RFC3339 в UTC без долей секунды.
func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
