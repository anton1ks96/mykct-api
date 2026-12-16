package domain

import "time"

// События push о задачах; значения уходят клиенту в data.event.
const (
	// EventAssigned - задачу назначили на пользователя или создали сразу на него.
	EventAssigned = "assigned"
	// EventComment - в задаче пользователя другой оставил комментарий.
	EventComment = "comment"
	// EventStatus - в задаче пользователя другой сменил статус без комментария.
	EventStatus = "status"
	// EventCommentReminder - пользователь изменил задачу и не оставил комментарий.
	EventCommentReminder = "comment_reminder"
	// EventDueToday - сегодня срок задачи пользователя.
	EventDueToday      = "due_today"
	EventDueSoon       = "due_soon"
	EventMissingResult = "missing_result"
)

// Notification - событие в очереди push.
type Notification struct {
	UserID     string
	Key        string // Ключ события: повторный разбор того же окна не даёт дублей
	Kind       string // Одно из Event*
	IssueID    int64
	JournalID  int64 // 0 - событие не про запись истории
	Title      string
	Body       string
	OccurredAt time.Time // Когда случилось в Redmine
	SendAt     time.Time // Когда разослать
	ExpiresAt  time.Time
}
