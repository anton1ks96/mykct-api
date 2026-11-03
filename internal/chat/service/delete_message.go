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
		s.quarantine(context.WithoutCancel(ctx), chatID, seq)
	}

	return nil
}

// quarantine переносит файлы удалённого сообщения под другой ключ: выданные
// ссылки на них перестают работать, а сами файлы, как и текст, остаются для
// разбора жалоб. Сбой удаление не отменяет: ссылки просто доживут свой срок.
func (s *Service) quarantine(ctx context.Context, chatID uuid.UUID, seq int64) {
	op := logger.NewLogOp(ctx, log, "quarantine")

	atts, err := s.attachments.ByMessages(ctx, []domain.MessageKey{{ChatID: chatID, Seq: seq}})
	if err != nil {
		op.Warn().Err(err).Str("chat_id", chatID.String()).Int64("seq", seq).Msg("failed to list attachments of deleted message")
		return
	}

	var moved []string
	for i := range atts {
		att := &atts[i]
		key := deletedKey(chatID, att.ID)
		if err := s.storage.Copy(ctx, att.StorageKey, key); err != nil {
			op.Warn().Err(err).Str("attachment_id", att.ID.String()).Msg("failed to copy file of deleted message")
			continue
		}
		if err := s.attachments.SetStorageKey(ctx, att.ID, key); err != nil {
			op.Warn().Err(err).Str("attachment_id", att.ID.String()).Msg("failed to move file of deleted message")
			continue
		}
		moved = append(moved, att.StorageKey)
	}

	if err := s.storage.Remove(ctx, moved); err != nil {
		op.Warn().Err(err).Str("chat_id", chatID.String()).Int64("seq", seq).Msg("failed to remove files of deleted message")
	}
}
