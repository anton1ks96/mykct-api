package service

import (
	"context"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	"github.com/google/uuid"
)

// Размеры страницы истории.
const (
	defaultPageSize = 50
	maxPageSize     = 100
)

// ListMessages возвращает страницу истории чата: последнюю, старее или новее
// заданного номера. Удалённые приходят надгробиями - дыру в seq видно.
func (s *Service) ListMessages(ctx context.Context, v *Viewer, chatID uuid.UUID, q domain.MessageQuery) (*domain.MessagePage, error) {
	op := logger.NewLogOp(ctx, log, "ListMessages")

	if _, err := s.access(ctx, v, chatID); err != nil {
		logFailure(op, err, "chat access denied")
		return nil, err
	}

	if q.Limit <= 0 {
		q.Limit = defaultPageSize
	}
	q.Limit = min(q.Limit, maxPageSize)

	page, err := s.messages.List(ctx, chatID, q)
	if err != nil {
		op.Failed(err).Str("chat_id", chatID.String()).Msg("failed to list messages")
		return nil, err
	}

	msgs := make([]*domain.Message, 0, len(page.Messages))
	for i := range page.Messages {
		msgs = append(msgs, &page.Messages[i])
	}
	if err := s.withAttachments(ctx, msgs); err != nil {
		op.Failed(err).Str("chat_id", chatID.String()).Msg("failed to load attachments")
		return nil, err
	}

	op.Debug().Str("chat_id", chatID.String()).Int("messages", len(page.Messages)).Msg("messages listed")

	return page, nil
}
