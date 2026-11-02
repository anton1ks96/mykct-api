package service

import (
	"context"
	"fmt"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/hub"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	"github.com/google/uuid"
)

// Subscribe открывает поток событий для чатов пользователя: сверяет состав,
// подписывает поток и только потом читает последние номера для события ready.
// В обратном порядке сообщение между чтением и подпиской потерялось бы.
func (s *Service) Subscribe(ctx context.Context, v *Viewer) (*hub.Subscriber, []domain.ChatCursor, error) {
	op := logger.NewLogOp(ctx, log, "Subscribe")

	if err := s.syncMembers(ctx, v); err != nil {
		op.Failed(err).Str("user_id", v.ID).Msg("failed to sync chat members")
	}

	chats, err := s.chats.Cursors(ctx, v.ID, v.Admin)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to list stream chats: %w", err)
	}

	ids := make([]uuid.UUID, 0, len(chats))
	for _, chat := range chats {
		ids = append(ids, chat.ChatID)
	}
	sub := s.events.Subscribe(v.ID, ids)

	cursors, err := s.chats.Cursors(ctx, v.ID, v.Admin)
	if err != nil {
		s.events.Unsubscribe(sub)
		return nil, nil, fmt.Errorf("failed to read chat cursors: %w", err)
	}

	op.Debug().Str("user_id", v.ID).Int("chats", len(ids)).Msg("stream subscribed")

	return sub, cursors, nil
}

// Unsubscribe закрывает поток событий.
func (s *Service) Unsubscribe(sub *hub.Subscriber) {
	s.events.Unsubscribe(sub)
}
