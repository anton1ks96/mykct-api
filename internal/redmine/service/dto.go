package service

import (
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
)

// AccountView - состояние привязки для клиента.
type AccountView struct {
	Linked      bool
	RedmineUser *domain.Ref // nil - не привязан
}

// ListIssuesInput - параметры списка задач.
type ListIssuesInput struct {
	Scope     string // ScopeAssigned, ScopeCreated или ScopeAll
	Status    string // StatusOpen, StatusClosed или StatusAll
	ProjectID int64  // 0 - все проекты
	Offset    int
	Limit     int // 1-100, иначе 25
}

// IssueList - страница задач.
type IssueList struct {
	Issues  []domain.Issue
	Total   int
	HasMore bool
}

// Comment - запись истории в карточке: комментарий и/или смена статуса.
type Comment struct {
	ID            int64
	User          domain.Ref
	Notes         string
	Private       bool
	StatusChanged bool
	StatusFrom    string // Имя прежнего статуса
	StatusTo      string // Имя нового статуса
	CreatedOn     time.Time
}

// IssueCard - карточка задачи.
type IssueCard struct {
	Issue    *domain.Issue
	Comments []Comment // По возрастанию времени
	WebURL   string    // Задача в вебе Redmine
}

// CreateIssueInput - новая задача. Нулевые необязательные поля не передаются.
type CreateIssueInput struct {
	ProjectID    int64
	TrackerID    int64 // 0 - трекер проекта по умолчанию
	Subject      string
	Description  string
	AssignedToID int64
	DueDate      string // YYYY-MM-DD
}

// UpdateIssueInput - изменение задачи. nil - поле не меняется; AssignedToID 0 -
// снять исполнителя; пустые Notes - без комментария.
type UpdateIssueInput struct {
	StatusID     *int64
	Description  *string
	AssignedToID *int64
	Notes        string
}

// UpdateResult - задача после изменения. Card nil - изменения сохранены, но
// Redmine не ответил на перечитывание.
type UpdateResult struct {
	Card       *IssueCard
	NotApplied []string // Поля запроса, которые Redmine молча не применил
}
