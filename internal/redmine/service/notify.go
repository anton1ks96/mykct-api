package service

import (
	"context"
	"errors"
	"strconv"
	"time"

	notificationservice "github.com/anton1ks96/mykct-api/internal/notification/service"
	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/pkg/collegetime"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

// Push о задачах: тип в data, канал Android, предел свежести и рассылки за прогон.
const (
	pushType     = "redmine_issue"
	pushChannel  = "redmine"
	pushTimeout  = 10 * time.Second
	notifyMaxAge = 12 * time.Hour
	sendBatch    = 200
)

// Notifier рассылает уведомление устройствам пользователей. Узкий интерфейс
// потребителя: реализуется сервисом модуля уведомлений.
type Notifier interface {
	NotifyUsers(ctx context.Context, userIDs []string, msg notificationservice.Message) error
}

// sendDue рассылает события, срок которых наступил. Строка захватывается до
// отправки: сбой FCM теряет push, зато второй инстанс его не задвоит.
func (s *Service) sendDue(ctx context.Context) int {
	op := logger.NewLogOp(ctx, log, "SendDue")

	now := s.now()
	due, err := s.notifications.Due(ctx, now, now.Add(-notifyMaxAge), sendBatch)
	if err != nil {
		op.Warn().Err(err).Msg("failed to list due redmine notifications")
		return 0
	}

	sent := 0
	for _, n := range due {
		if ctx.Err() != nil {
			break
		}

		// Напоминание о комментарии решается в момент отправки: Redmine недоступен -
		// строка ждёт следующего прогона, неактуальное - снимается без push
		push := true
		switch n.Kind {
		case domain.EventCommentReminder, domain.EventMissingResult, domain.EventDueToday, domain.EventDueSoon:
			actual, err := s.reminderActual(ctx, n)
			if err != nil {
				op.Warn().Err(err).Str("user_id", n.UserID).Int64("issue_id", n.IssueID).Msg("failed to check redmine reminder")
				continue
			}
			push = actual
		}

		claimed, err := s.notifications.Claim(ctx, n.UserID, n.Key, now)
		if err != nil {
			op.Warn().Err(err).Str("user_id", n.UserID).Msg("failed to claim redmine notification")
			continue
		}
		if !claimed || !push {
			continue
		}

		pushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pushTimeout)
		err = s.notifier.NotifyUsers(pushCtx, []string{n.UserID}, pushMessage(n))
		cancel()
		if err != nil {
			op.Warn().Err(err).Str("user_id", n.UserID).Int64("issue_id", n.IssueID).Msg("failed to send redmine push")
			continue
		}
		sent++
	}

	return sent
}

// reminderActual сообщает, нужно ли ещё напоминание. Нет привязки или задачи - не
// нужно; ошибка - Redmine не ответил, решить в следующий прогон.
func (s *Service) reminderActual(ctx context.Context, n domain.Notification) (bool, error) {
	account, err := s.openAccount(ctx, n.UserID)
	if errors.Is(err, domain.ErrNotLinked) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	issue, err := s.redmine.IssueJournals(ctx, account.APIKey, n.IssueID)
	switch {
	case errors.Is(err, domain.ErrNotFound), errors.Is(err, domain.ErrForbidden):
		return false, nil
	case err != nil:
		if errors.Is(s.redmineError(ctx, account, err), domain.ErrNotLinked) {
			return false, nil
		}
		return false, err
	}

	switch n.Kind {
	case domain.EventDueToday, domain.EventDueSoon:
		return dueFor(issue, account.RedmineUserID, s.now()) && issue.DueDate == collegetime.Today(n.SendAt), nil
	case domain.EventMissingResult:
		j := doneTransition(issue)
		return issue.AssignedToID() == account.RedmineUserID && j != nil && j.ID == n.JournalID && !hasResult(issue), nil
	default:
		return isMyLastJournal(issue, account.RedmineUserID, n.JournalID), nil
	}
}

// pushMessage собирает push: нажатие открывает задачу, уведомления одной задачи
// группируются.
func pushMessage(n domain.Notification) notificationservice.Message {
	issueID := strconv.FormatInt(n.IssueID, 10)
	return notificationservice.Message{
		Title: n.Title,
		Body:  n.Body,
		Data: map[string]string{
			"type":     pushType,
			"issue_id": issueID,
			"event":    n.Kind,
		},
		Thread:  "redmine:" + issueID,
		Channel: pushChannel,
	}
}
