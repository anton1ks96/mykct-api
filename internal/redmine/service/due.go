package service

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/pkg/collegetime"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

// dueReminders за один запрос в начале дня планирует оба напоминания.
func (s *Service) dueReminders(ctx context.Context, account *domain.Account) {
	op := logger.NewLogOp(ctx, log, "DueReminders")

	now := s.now()
	today := collegetime.Today(now)
	if account.DueCheckedOn == today {
		return
	}

	query := domain.IssueQuery{
		AssignedTo: strconv.FormatInt(account.RedmineUserID, 10),
		Status:     "open",
		DueDate:    today,
		Limit:      maxPageLimit,
	}
	var events []domain.Notification
	for page := 0; page < maxIssuePages; page++ {
		res, err := s.redmine.Issues(ctx, account.APIKey, query)
		if err != nil {
			op.Warn().Err(s.redmineError(ctx, account, err)).Str("user_id", account.UserID).Msg("failed to fetch due redmine issues")
			return
		}

		for i := range res.Issues {
			events = append(events, dueEvents(account, &res.Issues[i], now)...)
		}

		if len(res.Issues) < query.Limit {
			break
		}
		query.Offset += query.Limit
	}

	if _, err := s.notifications.Add(ctx, events); err != nil {
		op.Warn().Err(err).Str("user_id", account.UserID).Msg("failed to queue due reminders")
		return
	}
	if err := s.accounts.MarkDueChecked(ctx, account.UserID, today); err != nil {
		op.Warn().Err(err).Str("user_id", account.UserID).Msg("failed to mark due check")
		return
	}
	account.DueCheckedOn = today
}

func dueFor(issue *domain.Issue, me int64, now time.Time) bool {
	return issue.DueDate == collegetime.Today(now) && issue.AssignedToID() == me && !issue.Status.IsClosed &&
		!isDone(issue.Status) && !strings.EqualFold(strings.TrimSpace(issue.Status.Name), "Archive")
}

// Redmine хранит только дату. Срок истекает в полночь следующего дня.
// Опрос изменений и ежедневный проход используют одинаковые ключи.
func dueEvents(account *domain.Account, issue *domain.Issue, now time.Time) []domain.Notification {
	if !dueFor(issue, account.RedmineUserID, now) {
		return nil
	}
	local := now.In(collegetime.TZ())
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, collegetime.TZ())
	key := strconv.FormatInt(issue.ID, 10) + ":" + issue.DueDate
	w := watchContext{userID: account.UserID}
	var events []domain.Notification
	if now.Sub(start) <= notifyMaxAge && !issue.CreatedOn.After(start) {
		events = append(events, w.event("d:"+key, domain.EventDueToday, issue, 0, pushTitle(issue), "Сегодня последний день выполнения задачи", start))
	}
	events = append(events, w.event("d2:"+key, domain.EventDueSoon, issue, 0, pushTitle(issue), "До конца срока задачи осталось 2 часа", start.Add(22*time.Hour)))
	return events
}
