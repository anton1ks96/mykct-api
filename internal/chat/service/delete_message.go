package service

import (
	"context"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	"github.com/google/uuid"
)

// DeleteMessage помечает сообщение удалённым. Только администратор; повторное
// удаление ошибкой не считается.
func (s *Service) DeleteMessage(ctx context.Context, v *Viewer, chatID uuid.UUID, seq int64) error {
	op := logger.NewLogOp(ctx, log, "DeleteMessage")

	if !v.Admin {
		logFailure(op, domain.ErrNotAdmin, "message deletion denied")
		return domain.ErrNotAdmin
	}

	if _, err := s.access(ctx, v, chatID); err != nil {
		logFailure(op, err, "chat access denied")
		return err
	}

	deleted, err := s.messages.MarkDeleted(ctx, chatID, seq, v.ID, s.now().UTC())
	if err != nil {
		logFailure(op, err, "failed to delete message")
		return err
	}

	if deleted {
		s.events.Publish(chatID, domain.Event{Type: domain.EventMessageDeleted, ChatID: chatID, Seq: seq})
	}

	return nil
}
