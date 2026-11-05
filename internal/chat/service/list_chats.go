package service

import (
	"context"
	"fmt"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

// ListChats возвращает чаты пользователя, предварительно сверив их состав со
// снимком групп. Персоналу (админу, преподавателю) - все чаты.
func (s *Service) ListChats(ctx context.Context, v *Viewer) ([]ChatView, error) {
	op := logger.NewLogOp(ctx, log, "ListChats")

	// Сбой сверки не повод оставлять без списка: состав поправит следующий запрос
	if err := s.syncMembers(ctx, v); err != nil {
		op.Failed(err).Str("user_id", v.ID).Msg("failed to sync chat members")
	}

	var (
		summaries []domain.ChatSummary
		err       error
	)
	if v.Staff {
		summaries, err = s.chats.ListAll(ctx)
	} else {
		summaries, err = s.chats.ListByMember(ctx, v.ID)
	}
	if err != nil {
		op.Failed(err).Str("user_id", v.ID).Msg("failed to list chats")
		return nil, fmt.Errorf("failed to list chats: %w", err)
	}

	// Превью последнего сообщения показывает и его вложение
	var last []*domain.Message
	for i := range summaries {
		if summaries[i].LastMessage != nil {
			last = append(last, summaries[i].LastMessage)
		}
	}
	if err := s.withAttachments(ctx, last); err != nil {
		op.Failed(err).Str("user_id", v.ID).Msg("failed to load attachments")
		return nil, fmt.Errorf("failed to load attachments: %w", err)
	}

	now := s.now()
	views := make([]ChatView, 0, len(summaries))
	for i := range summaries {
		views = append(views, newChatView(&summaries[i], v, now))
	}

	op.Debug().Str("user_id", v.ID).Int("chats", len(views)).Msg("chats listed")

	return views, nil
}

// newChatView собирает чат для выдачи пользователю.
func newChatView(summary *domain.ChatSummary, v *Viewer, now time.Time) ChatView {
	title := chatTitle(&summary.Chat, now)
	if v.Staff {
		title = staffTitle(&summary.Chat, title)
	}

	return ChatView{
		ID:          summary.ID,
		Kind:        summary.Kind,
		Title:       title,
		LastSeq:     summary.LastSeq,
		CanWrite:    canWrite(&summary.Chat, v),
		UnreadCount: summary.UnreadCount,
		LastMessage: summary.LastMessage,
	}
}

// canWrite - может ли пользователь писать в чат. Участие проверяется до неё.
func canWrite(chat *domain.Chat, v *Viewer) bool {
	return v.Staff || chat.WritePolicy == domain.WriteMembers
}
