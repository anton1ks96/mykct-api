package service

import (
	"context"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	"github.com/google/uuid"
)

// MarkRead отмечает чат прочитанным до seq и сообщает об этом другим
// устройствам пользователя. У администратора, который не участник, отметки
// нет - запрос ничего не меняет.
func (s *Service) MarkRead(ctx context.Context, v *Viewer, chatID uuid.UUID, seq int64) error {
	op := logger.NewLogOp(ctx, log, "MarkRead")

	acc, err := s.chats.FindAccess(ctx, chatID, v.ID)
	if err != nil {
		logFailure(op, err, "chat access denied")
		return err
	}
	if !acc.Member {
		if v.Admin {
			return nil
		}
		logFailure(op, domain.ErrChatNotFound, "chat access denied")
		return domain.ErrChatNotFound
	}

	read, moved, err := s.chats.MarkRead(ctx, chatID, v.ID, seq)
	if err != nil {
		return err
	}

	// Только сдвиг рассылается: повтор той же отметки другим устройствам не нужен
	if moved {
		s.events.PublishToUser(v.ID, domain.Event{Type: domain.EventRead, ChatID: chatID, Seq: read})
		op.Debug().Str("chat_id", chatID.String()).Int64("seq", read).Msg("chat read")
	}

	return nil
}

// ListMembers возвращает участников чата по имени. Видят их участники и
// администратор.
func (s *Service) ListMembers(ctx context.Context, v *Viewer, chatID uuid.UUID) ([]domain.Member, error) {
	op := logger.NewLogOp(ctx, log, "ListMembers")

	if _, err := s.access(ctx, v, chatID); err != nil {
		logFailure(op, err, "chat access denied")
		return nil, err
	}

	members, err := s.chats.Members(ctx, chatID)
	if err != nil {
		return nil, err
	}

	op.Debug().Str("chat_id", chatID.String()).Int("members", len(members)).Msg("members listed")

	return members, nil
}
