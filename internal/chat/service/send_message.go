package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	"github.com/google/uuid"
)

// SendMessage добавляет сообщение в чат. Повтор с тем же client_id отдаёт уже
// созданное сообщение: клиент повторяет отправку после обрыва без дублей.
func (s *Service) SendMessage(ctx context.Context, v *Viewer, in SendMessageInput) (*domain.Message, error) {
	op := logger.NewLogOp(ctx, log, "SendMessage")

	// 1. Текст и вложения: пробелы по краям не считаются, пустой текст - только
	// с вложениями
	content := strings.TrimSpace(in.Content)
	if content == "" && len(in.AttachmentIDs) == 0 {
		logFailure(op, domain.ErrEmptyMessage, "empty message rejected")
		return nil, domain.ErrEmptyMessage
	}
	if utf8.RuneCountInString(content) > s.cfg.MessageMaxLength {
		logFailure(op, domain.ErrMessageTooLong, "long message rejected")
		return nil, domain.ErrMessageTooLong
	}
	if strings.ContainsRune(content, 0) {
		logFailure(op, domain.ErrInvalidContent, "message with NUL rejected")
		return nil, domain.ErrInvalidContent
	}
	if len(in.AttachmentIDs) > maxAttachments {
		err := &domain.AttachmentFieldError{Field: "attachment_ids"}
		logFailure(op, err, "too many attachments")
		return nil, err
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

	// 3. Повтор отдаётся до проверки вложений: они уже прикреплены. Удалённое
	// отдаётся без вложений, хендлер ответит надгробием
	existing, err := s.repeated(ctx, chat.ID, v.ID, in.ClientID)
	if err == nil {
		op.Debug().Str("chat_id", chat.ID.String()).Int64("seq", existing.Seq).Msg("message repeated")
		return existing, nil
	}
	if !errors.Is(err, domain.ErrMessageNotFound) {
		return nil, fmt.Errorf("failed to check repeated message: %w", err)
	}

	// 4. Файлы: загружены ровно заявленного размера и перенесены в постоянные
	// ключи. Не нашлись - их мог уже отправить параллельный запрос с этим client_id
	if err := s.prepareAttachments(ctx, v, chat.ID, in.AttachmentIDs); err != nil {
		if errors.Is(err, domain.ErrAttachmentNotUploaded) {
			if existing, findErr := s.repeated(ctx, chat.ID, v.ID, in.ClientID); findErr == nil {
				return existing, nil
			}
		}
		logFailure(op, err, "attachments are not ready")
		return nil, err
	}

	// 5. Запись с номером под блокировкой чата и привязкой вложений
	msg, isNew, err := s.messages.Create(ctx, &domain.Message{
		ChatID:     chat.ID,
		ClientID:   in.ClientID,
		SenderID:   v.ID,
		SenderName: v.Name,
		Content:    content,
		CreatedAt:  s.now().UTC(),
	}, in.AttachmentIDs)
	if err != nil {
		logFailure(op, err, "failed to store message")
		return nil, fmt.Errorf("failed to store message: %w", err)
	}

	// 6. Сообщение уже в базе: обрыв клиента дальше ничего не отменяет, а сбой
	// подгрузки вложений не отменяет рассылку
	ctx = context.WithoutCancel(ctx)
	var loadErr error
	if len(in.AttachmentIDs) > 0 || !isNew {
		loadErr = s.withAttachments(ctx, []*domain.Message{msg})
	}

	op.Info().Str("chat_id", chat.ID.String()).Int64("seq", msg.Seq).Bool("new", isNew).
		Int("attachments", len(msg.Attachments)).Msg("message sent")

	// 7. Событие, отметка прочтения на других устройствах отправителя и
	// уведомление - только для новой вставки: о повторе уже разослано
	if isNew {
		s.events.Publish(msg.ChatID, domain.Event{Type: domain.EventMessage, ChatID: msg.ChatID, Seq: msg.Seq, Message: msg})
		s.events.PublishToUser(v.ID, domain.Event{Type: domain.EventRead, ChatID: msg.ChatID, Seq: msg.Seq})
		s.enqueuePush(chat, msg)
	}
	if loadErr != nil {
		op.Failed(loadErr).Str("chat_id", chat.ID.String()).Int64("seq", msg.Seq).Msg("failed to load attachments")
		return nil, fmt.Errorf("failed to load attachments: %w", loadErr)
	}

	return msg, nil
}

// repeated отдаёт уже отправленное сообщение с этим client_id вместе с
// вложениями; нет такого - domain.ErrMessageNotFound.
func (s *Service) repeated(ctx context.Context, chatID uuid.UUID, senderID string, clientID uuid.UUID) (*domain.Message, error) {
	msg, err := s.messages.FindByClientID(ctx, chatID, senderID, clientID)
	if err != nil {
		return nil, err
	}
	if err := s.withAttachments(ctx, []*domain.Message{msg}); err != nil {
		return nil, fmt.Errorf("failed to load attachments: %w", err)
	}
	return msg, nil
}
