package service

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/pkg/collegetime"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

// dueReminders раз в день колледжа после REDMINE_DUE_REMINDER_HOUR ставит напоминания
// о задачах со сроком сегодня. Ключ с датой не даёт второго за день.
func (s *Service) dueReminders(ctx context.Context, account *domain.Account) {
	op := logger.NewLogOp(ctx, log, "DueReminders")

	now := s.now()
	today := collegetime.Today(now)
	if now.In(collegetime.TZ()).Hour() < s.cfg.DueReminderHour || account.DueCheckedOn == today {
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
			if event, ok := s.dueEvent(account, &res.Issues[i], now); ok {
				events = append(events, event)
			}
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

// dueEvent - напоминание о сроке задачи на мне: срок сегодня, час наступил, статус не
// закрыт и не из пропускаемых. Ключ общий для утреннего прохода и опроса.
func (s *Service) dueEvent(account *domain.Account, issue *domain.Issue, now time.Time) (domain.Notification, bool) {
	today := collegetime.Today(now)
	if issue.DueDate != today || issue.AssignedToID() != account.RedmineUserID || issue.Status.IsClosed ||
		slices.Contains(s.cfg.DueSkipStatusIDs, issue.Status.ID) || now.In(collegetime.TZ()).Hour() < s.cfg.DueReminderHour {
		return domain.Notification{}, false
	}

	return watchContext{userID: account.UserID}.event("d:"+strconv.FormatInt(issue.ID, 10)+":"+today,
		domain.EventDueToday, issue, 0, pushTitle(issue), "Сегодня срок задачи", now), true
}
