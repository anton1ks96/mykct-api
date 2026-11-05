package service

import (
	"context"
	"strconv"
	"time"

	notificationservice "github.com/anton1ks96/mykct-api/internal/notification/service"
	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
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

		claimed, err := s.notifications.Claim(ctx, n.UserID, n.Key, now)
		if err != nil {
			op.Warn().Err(err).Str("user_id", n.UserID).Msg("failed to claim redmine notification")
			continue
		}
		if !claimed {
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
