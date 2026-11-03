package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	"github.com/google/uuid"
)

// Сроки вложения: форма загрузки и ожидание отправки. Короткая форма сужает
// окно, в которое загрузчик может перезалить файл тем же размером и типом.
const (
	uploadTTL     = 15 * time.Minute
	attachmentTTL = time.Hour
)

// cleanupBatch - сколько брошенных вложений чистит один проход: остальные
// возьмёт следующий.
const cleanupBatch = 500

// CreateAttachment заводит вложение и выдаёт форму загрузки прямо в хранилище.
// Квота считается здесь, по заявленному размеру, - до того как байты пошли.
func (s *Service) CreateAttachment(ctx context.Context, v *Viewer, in CreateAttachmentInput) (*AttachmentUpload, error) {
	op := logger.NewLogOp(ctx, log, "CreateAttachment")

	// 1. Заявка: имя, тип по расширению, размер, превью
	name := strings.TrimSpace(in.Name)
	if field := invalidField(name, &in); field != "" {
		err := &domain.AttachmentFieldError{Field: field}
		logFailure(op, err, "invalid attachment rejected")
		return nil, err
	}
	media, ok := mediaTypeOf(name)
	if !ok {
		logFailure(op, domain.ErrAttachmentTypeNotAllowed, "attachment type rejected")
		return nil, domain.ErrAttachmentTypeNotAllowed
	}
	if in.Size > s.cfg.MaxFileBytes {
		logFailure(op, domain.ErrAttachmentTooLarge, "large attachment rejected")
		return nil, domain.ErrAttachmentTooLarge
	}

	// 2. Загружать можно только туда, куда можно писать
	chat, err := s.access(ctx, v, in.ChatID)
	if err != nil {
		logFailure(op, err, "chat access denied")
		return nil, err
	}
	if !canWrite(chat, v) {
		logFailure(op, domain.ErrReadOnly, "read-only chat")
		return nil, domain.ErrReadOnly
	}

	// 3. Резерв в квоте
	now := s.now().UTC()
	id := uuid.New()
	att := &domain.Attachment{
		ID:         id,
		ChatID:     chat.ID,
		UploaderID: v.ID,
		Kind:       media.kind,
		MIME:       media.mime,
		Name:       name,
		Size:       in.Size,
		Width:      in.Width,
		Height:     in.Height,
		DurationMS: in.DurationMS,
		Thumb:      in.Thumb,
		StorageKey: uploadKey(chat.ID, id),
		Status:     domain.AttachmentPending,
		CreatedAt:  now,
		ExpiresAt:  now.Add(attachmentTTL),
	}
	if err := s.attachments.Reserve(ctx, att, s.quota(v), now); err != nil {
		logFailure(op, err, "attachment not reserved")
		return nil, err
	}

	// 4. Форма загрузки под точный ключ, тип и размер
	form, err := s.storage.PresignUpload(ctx, att.StorageKey, att.MIME, att.Size, now.Add(uploadTTL))
	if err != nil {
		op.Failed(err).Str("attachment_id", id.String()).Msg("failed to presign upload")
		return nil, fmt.Errorf("failed to presign upload: %w", err)
	}

	op.Info().Str("chat_id", chat.ID.String()).Str("attachment_id", id.String()).Str("kind", att.Kind).
		Int64("size", att.Size).Msg("attachment created")

	return &AttachmentUpload{Attachment: *att, Form: *form}, nil
}

// quota - квота пользователя: у администратора её нет.
func (s *Service) quota(v *Viewer) domain.Quota {
	if v.Admin {
		return domain.Quota{}
	}
	return domain.Quota{DayBytes: s.cfg.QuotaDayBytes, WeekBytes: s.cfg.QuotaWeekBytes}
}

// prepareAttachments проверяет, что файлы вложений загружены ровно заявленного
// размера, и переносит их в постоянные ключи. Уже перенесённые не трогает.
func (s *Service) prepareAttachments(ctx context.Context, v *Viewer, chatID uuid.UUID, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}

	atts, err := s.attachments.FindUnbound(ctx, chatID, v.ID, ids, s.now())
	if err != nil {
		return err
	}

	// 1. Все файлы на месте и ровно заявленного размера - до переноса любого:
	// клиент сразу узнает обо всех незагруженных, а перенесённые не повиснут.
	// Политика и так не пустила бы другой размер, проверка - на всякий случай
	byID := make(map[uuid.UUID]*domain.Attachment, len(atts))
	for i := range atts {
		byID[atts[i].ID] = &atts[i]
	}
	var missing []uuid.UUID
	for _, id := range ids {
		att, ok := byID[id]
		if !ok {
			missing = append(missing, id)
			continue
		}
		if att.Status == domain.AttachmentReady {
			continue
		}

		size, err := s.storage.Size(ctx, att.StorageKey)
		switch {
		case errors.Is(err, domain.ErrAttachmentNotUploaded), err == nil && size != att.Size:
			missing = append(missing, id)
		case err != nil:
			return err
		}
	}
	if len(missing) > 0 {
		return &domain.NotUploadedError{IDs: missing}
	}

	// 2. Перенос: копия в постоянный ключ, отметка в базе и только потом
	// удаление загрузочного. Сбой между шагами повторяется с начала: файл ещё
	// лежит под загрузочным ключом
	var uploads []string
	for i := range atts {
		att := &atts[i]
		if att.Status == domain.AttachmentReady {
			continue
		}

		key := fileKey(chatID, att.ID)
		if err := s.storage.Copy(ctx, att.StorageKey, key); err != nil {
			return err
		}
		if err := s.attachments.MarkReady(ctx, att.ID, key); err != nil {
			return err
		}
		uploads = append(uploads, att.StorageKey)
	}

	// Не удалилось - уберёт правило бакета на UploadPrefix
	if err := s.storage.Remove(context.WithoutCancel(ctx), uploads); err != nil {
		logger.NewLogOp(ctx, log, "prepareAttachments").Warn().Err(err).Msg("failed to remove upload objects")
	}

	return nil
}

// withAttachments подгружает вложения сообщений и подписывает ссылки на них.
// У удалённых сообщений вложений в выдаче нет.
func (s *Service) withAttachments(ctx context.Context, msgs []*domain.Message) error {
	keys := make([]domain.MessageKey, 0, len(msgs))
	for _, msg := range msgs {
		if !msg.Deleted() {
			keys = append(keys, domain.MessageKey{ChatID: msg.ChatID, Seq: msg.Seq})
		}
	}
	if len(keys) == 0 {
		return nil
	}

	atts, err := s.attachments.ByMessages(ctx, keys)
	if err != nil {
		return err
	}

	expiresAt := s.now().UTC().Add(s.cfg.MediaURLTTL)
	byMessage := make(map[domain.MessageKey][]domain.Attachment, len(keys))
	for i := range atts {
		att := atts[i]
		url, err := s.storage.PresignDownload(ctx, att.StorageKey, att.MIME, contentDisposition(&att), s.cfg.MediaURLTTL)
		if err != nil {
			return err
		}
		att.URL, att.URLExpiresAt = url, expiresAt

		key := domain.MessageKey{ChatID: att.ChatID, Seq: att.MessageSeq}
		byMessage[key] = append(byMessage[key], att)
	}

	for _, msg := range msgs {
		msg.Attachments = byMessage[domain.MessageKey{ChatID: msg.ChatID, Seq: msg.Seq}]
	}

	return nil
}

// DeleteExpired удаляет брошенные вложения: сначала файлы, потом строки. В
// обратном порядке сбой хранилища оставил бы файл без строки навсегда, а так
// строку возьмёт следующий проход. Реализует postgres.ExpiryCleaner.
func (s *Service) DeleteExpired(ctx context.Context) (int64, error) {
	now := s.now()
	atts, err := s.attachments.ListExpired(ctx, now, cleanupBatch)
	if err != nil || len(atts) == 0 {
		return 0, err
	}

	// Загрузочный ключ - всегда: после переноса по живой ещё форме его могли
	// залить заново
	keys := make([]string, 0, 2*len(atts))
	ids := make([]uuid.UUID, 0, len(atts))
	for i := range atts {
		att := &atts[i]
		keys = append(keys, att.StorageKey)
		if upload := uploadKey(att.ChatID, att.ID); upload != att.StorageKey {
			keys = append(keys, upload)
		}
		ids = append(ids, att.ID)
	}
	if err := s.storage.Remove(ctx, keys); err != nil {
		return 0, fmt.Errorf("failed to remove abandoned files: %w", err)
	}

	return s.attachments.DeleteExpired(ctx, ids, now)
}
