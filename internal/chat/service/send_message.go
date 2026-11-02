package service

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

// SendMessage добавляет сообщение в чат. Повтор с тем же client_id отдаёт уже
// созданное сообщение: клиент повторяет отправку после обрыва без дублей.
func (s *Service) SendMessage(ctx context.Context, v *Viewer, in SendMessageInput) (*domain.Message, error) {
	op := logger.NewLogOp(ctx, log, "SendMessage")

	// 1. Текст: пробелы по краям не считаются
	content := strings.TrimSpace(in.Content)
	if content == "" {
		logFailure(op, domain.ErrEmptyMessage, "empty message rejected")
		return nil, domain.ErrEmptyMessage
	}
	if utf8.RuneCountInString(content) > s.cfg.MessageMaxLength {
		logFailure(op, domain.ErrMessageTooLong, "long message rejected")
		return nil, domain.ErrMessageTooLong
	}

	// 2. Участие и право писать
	chat, err := s.access(ctx, v, in.ChatID)
	if err != nil {
		logFailure(op, err, "chat access denied")
		return nil, err
	}
	if !canWrite(chat, v) {
		logFailure(op, domain.ErrReadOnly, "read-only chat")
		return nil, domain.ErrReadOnly
	}

	// 3. Запись с номером под блокировкой чата
	msg, isNew, err := s.messages.Create(ctx, &domain.Message{
		ChatID:     in.ChatID,
		ClientID:   in.ClientID,
		SenderID:   v.ID,
		SenderName: v.Name,
		Content:    content,
		CreatedAt:  s.now().UTC(),
	})
	if err != nil {
		logFailure(op, err, "failed to store message")
		return nil, fmt.Errorf("failed to store message: %w", err)
	}

	op.Info().Str("chat_id", in.ChatID.String()).Int64("seq", msg.Seq).Bool("new", isNew).
		Msg("message sent")

	// 4. Событие - после коммита и только для новой вставки: повтор уже разослан
	if isNew {
		s.events.Publish(msg.ChatID, domain.Event{Type: domain.EventMessage, ChatID: msg.ChatID, Seq: msg.Seq, Message: msg})
	}

	return msg, nil
}
