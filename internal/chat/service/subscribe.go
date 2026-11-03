package service

import (
	"context"
	"fmt"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/hub"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	"github.com/google/uuid"
)

// subscribeAttempts - сколько раз переподписаться, если состав чатов меняется
// прямо во время подписки.
const subscribeAttempts = 3

// Subscribe открывает поток событий для чатов пользователя: сверяет состав,
// подписывает поток и только потом читает последние номера для события ready.
// В обратном порядке сообщение между чтением и подпиской потерялось бы.
// Администратор подписан на все чаты, и на заведённые позже тоже.
func (s *Service) Subscribe(ctx context.Context, v *Viewer) (*hub.Subscriber, []domain.ChatCursor, error) {
	op := logger.NewLogOp(ctx, log, "Subscribe")

	if err := s.syncMembers(ctx, v); err != nil {
		op.Failed(err).Str("user_id", v.ID).Msg("failed to sync chat members")
	}

	if v.Admin {
		sub := s.events.SubscribeAll(v.ID)
		cursors, err := s.chats.Cursors(ctx, v.ID, true)
		if err != nil {
			s.events.Unsubscribe(sub)
			return nil, nil, fmt.Errorf("failed to read chat cursors: %w", err)
		}
		return sub, cursors, nil
	}

	chats, err := s.chats.Cursors(ctx, v.ID, false)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to list stream chats: %w", err)
	}

	// Синк с другого устройства может сменить состав между чтением набора и
	// подпиской - DropUser такой поток ещё не видел. Номера после подписки
	// показывают свежий набор: не совпал - подписываемся на него
	for attempt := 1; ; attempt++ {
		sub := s.events.Subscribe(v.ID, chatIDs(chats))

		cursors, err := s.chats.Cursors(ctx, v.ID, false)
		if err != nil {
			s.events.Unsubscribe(sub)
			return nil, nil, fmt.Errorf("failed to read chat cursors: %w", err)
		}
		if sameChats(chats, cursors) {
			op.Debug().Str("user_id", v.ID).Int("chats", len(cursors)).Msg("stream subscribed")
			return sub, cursors, nil
		}

		s.events.Unsubscribe(sub)
		if attempt == subscribeAttempts {
			return nil, nil, fmt.Errorf("chat membership kept changing during %d subscribe attempts", attempt)
		}
		chats = cursors
	}
}

// chatIDs - чаты из прочитанных номеров.
func chatIDs(cursors []domain.ChatCursor) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(cursors))
	for _, cursor := range cursors {
		ids = append(ids, cursor.ChatID)
	}
	return ids
}

// sameChats - тот же ли набор чатов в двух чтениях номеров.
func sameChats(a, b []domain.ChatCursor) bool {
	if len(a) != len(b) {
		return false
	}
	ids := make(map[uuid.UUID]struct{}, len(a))
	for _, cursor := range a {
		ids[cursor.ChatID] = struct{}{}
	}
	for _, cursor := range b {
		if _, ok := ids[cursor.ChatID]; !ok {
			return false
		}
	}
	return true
}

// Unsubscribe закрывает поток событий.
func (s *Service) Unsubscribe(sub *hub.Subscriber) {
	s.events.Unsubscribe(sub)
}
