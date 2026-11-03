package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/repository"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// Соответствие интерфейсу проверяется на этапе компиляции.
var _ repository.AttachmentRepository = (*AttachmentRepository)(nil)

// quotaLockSpace - пространство advisory-замков квоты ('CHAT'). Замок из двух
// int4 не пересекается с однобайтовым bigint-замком golang-migrate.
const quotaLockSpace = 0x43484154

// attachmentColumns - колонки вложения для SELECT.
const attachmentColumns = `id, chat_id, uploader_id, kind, mime, name, size, width, height,
	duration_ms, thumb, storage_key, status, message_seq, position, created_at, expires_at`

// attachmentRow - строка таблицы chat_attachments. Доменная модель про db не знает.
type attachmentRow struct {
	ID         uuid.UUID     `db:"id"`
	ChatID     uuid.UUID     `db:"chat_id"`
	UploaderID string        `db:"uploader_id"`
	Kind       string        `db:"kind"`
	MIME       string        `db:"mime"`
	Name       string        `db:"name"`
	Size       int64         `db:"size"`
	Width      int           `db:"width"`
	Height     int           `db:"height"`
	DurationMS int           `db:"duration_ms"`
	Thumb      []byte        `db:"thumb"`
	StorageKey string        `db:"storage_key"`
	Status     string        `db:"status"`
	MessageSeq sql.NullInt64 `db:"message_seq"`
	Position   int           `db:"position"`
	CreatedAt  time.Time     `db:"created_at"`
	ExpiresAt  sql.NullTime  `db:"expires_at"`
}

// toDomain переводит строку в доменную модель.
func (r *attachmentRow) toDomain() domain.Attachment {
	return domain.Attachment{
		ID:         r.ID,
		ChatID:     r.ChatID,
		UploaderID: r.UploaderID,
		Kind:       r.Kind,
		MIME:       r.MIME,
		Name:       r.Name,
		Size:       r.Size,
		Width:      r.Width,
		Height:     r.Height,
		DurationMS: r.DurationMS,
		Thumb:      r.Thumb,
		StorageKey: r.StorageKey,
		Status:     r.Status,
		MessageSeq: r.MessageSeq.Int64,
		Position:   r.Position,
		CreatedAt:  r.CreatedAt,
		ExpiresAt:  r.ExpiresAt.Time,
	}
}

// AttachmentRepository хранит вложения сообщений в PostgreSQL.
type AttachmentRepository struct {
	db *sqlx.DB
}

// NewAttachmentRepository создаёт хранилище вложений поверх клиента PostgreSQL.
func NewAttachmentRepository(db *sqlx.DB) *AttachmentRepository {
	return &AttachmentRepository{db: db}
}

// quotaUsage - сколько загрузчик уже занял за окна квоты.
type quotaUsage struct {
	Day  int64 `db:"day"`
	Week int64 `db:"week"`
}

// Reserve заводит вложение, если оно влезает в квоту. Замок берётся на
// пользователя в той же транзакции, что и подсчёт со вставкой: сумма после
// замка видит все загрузки прежних держателей. Считаются и незагруженные
// вложения - иначе пачка параллельных заявок прошла бы мимо квоты.
func (r *AttachmentRepository) Reserve(ctx context.Context, att *domain.Attachment, quota domain.Quota, now time.Time) error {
	op := logger.NewLogOp(ctx, log, "Reserve")

	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		op.Failed(err).Msg("failed to begin transaction")
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, setLockTimeout); err != nil {
		return fmt.Errorf("failed to set lock timeout: %w", err)
	}

	if quota.Limited() {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1, hashtext($2))`,
			quotaLockSpace, att.UploaderID); err != nil {
			op.Failed(err).Str("user_id", att.UploaderID).Msg("failed to lock quota")
			return fmt.Errorf("failed to lock quota: %w", err)
		}

		// Брошенная заявка перестаёт занимать квоту в свой срок, а не при
		// проходе чистки
		var used quotaUsage
		err := tx.GetContext(ctx, &used, `
			SELECT COALESCE(SUM(size) FILTER (WHERE created_at > $2), 0) AS day,
				COALESCE(SUM(size), 0) AS week
			FROM chat_attachments
			WHERE uploader_id = $1 AND created_at > $3
				AND (message_seq IS NOT NULL OR expires_at > $4)`,
			att.UploaderID, now.Add(-24*time.Hour), now.Add(-7*24*time.Hour), now)
		if err != nil {
			op.Failed(err).Str("user_id", att.UploaderID).Msg("failed to count quota")
			return fmt.Errorf("failed to count quota: %w", err)
		}

		if quota.DayBytes > 0 && used.Day+att.Size > quota.DayBytes {
			return &domain.QuotaError{Window: domain.QuotaDay, Limit: quota.DayBytes, Used: used.Day}
		}
		if quota.WeekBytes > 0 && used.Week+att.Size > quota.WeekBytes {
			return &domain.QuotaError{Window: domain.QuotaWeek, Limit: quota.WeekBytes, Used: used.Week}
		}
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO chat_attachments (id, chat_id, uploader_id, kind, mime, name, size, width, height,
			duration_ms, thumb, storage_key, status, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		att.ID, att.ChatID, att.UploaderID, att.Kind, att.MIME, att.Name, att.Size, att.Width,
		att.Height, att.DurationMS, att.Thumb, att.StorageKey, att.Status, att.CreatedAt, att.ExpiresAt)
	if err != nil {
		op.Failed(err).Str("user_id", att.UploaderID).Msg("failed to insert attachment")
		return fmt.Errorf("failed to insert attachment: %w", err)
	}

	if err := tx.Commit(); err != nil {
		op.Failed(err).Msg("failed to commit attachment")
		return fmt.Errorf("failed to commit attachment: %w", err)
	}

	op.Debug().Str("user_id", att.UploaderID).Int64("size", att.Size).Msg("attachment reserved")

	return nil
}

// FindUnbound возвращает неотправленные и непросроченные вложения загрузчика
// в чате из списка ids.
func (r *AttachmentRepository) FindUnbound(
	ctx context.Context,
	chatID uuid.UUID,
	uploaderID string,
	ids []uuid.UUID,
	now time.Time,
) ([]domain.Attachment, error) {
	op := logger.NewLogOp(ctx, log, "FindUnbound")

	query := `SELECT ` + attachmentColumns + `
		FROM chat_attachments
		WHERE id = ANY($1::uuid[]) AND chat_id = $2 AND uploader_id = $3
			AND message_seq IS NULL AND expires_at > $4`

	var rows []attachmentRow
	if err := r.db.SelectContext(ctx, &rows, query, uuidStrings(ids), chatID, uploaderID, now); err != nil {
		op.Failed(err).Str("chat_id", chatID.String()).Msg("failed to find attachments")
		return nil, fmt.Errorf("failed to find attachments: %w", err)
	}

	return attachments(rows), nil
}

// MarkReady отмечает файл проверенным и лежащим под постоянным ключом.
func (r *AttachmentRepository) MarkReady(ctx context.Context, id uuid.UUID, storageKey string) error {
	op := logger.NewLogOp(ctx, log, "MarkReady")

	res, err := r.db.ExecContext(ctx,
		`UPDATE chat_attachments SET status = $2, storage_key = $3 WHERE id = $1 AND message_seq IS NULL`,
		id, domain.AttachmentReady, storageKey)
	if err != nil {
		op.Failed(err).Str("attachment_id", id.String()).Msg("failed to mark attachment ready")
		return fmt.Errorf("failed to mark attachment ready: %w", err)
	}

	// Строку вычистили или её уже отправил параллельный запрос
	if updated, _ := res.RowsAffected(); updated == 0 {
		return &domain.NotUploadedError{IDs: []uuid.UUID{id}}
	}

	return nil
}

// SetStorageKey меняет ключ файла вложения: файл переехал.
func (r *AttachmentRepository) SetStorageKey(ctx context.Context, id uuid.UUID, storageKey string) error {
	if _, err := r.db.ExecContext(ctx, `UPDATE chat_attachments SET storage_key = $2 WHERE id = $1`,
		id, storageKey); err != nil {
		logger.NewLogOp(ctx, log, "SetStorageKey").Failed(err).Str("attachment_id", id.String()).
			Msg("failed to set storage key")
		return fmt.Errorf("failed to set storage key: %w", err)
	}

	return nil
}

// ByMessages возвращает вложения сообщений, по порядку внутри каждого.
func (r *AttachmentRepository) ByMessages(ctx context.Context, keys []domain.MessageKey) ([]domain.Attachment, error) {
	if len(keys) == 0 {
		return nil, nil
	}

	op := logger.NewLogOp(ctx, log, "ByMessages")

	chats := make([]string, 0, len(keys))
	seqs := make([]int64, 0, len(keys))
	for _, key := range keys {
		chats = append(chats, key.ChatID.String())
		seqs = append(seqs, key.Seq)
	}

	// Колонки unnest названы иначе, чем у вложений, - список колонок без псевдонимов
	query := `SELECT ` + attachmentColumns + `
		FROM chat_attachments
		JOIN unnest($1::uuid[], $2::bigint[]) AS k(key_chat, key_seq)
			ON chat_id = k.key_chat AND message_seq = k.key_seq
		ORDER BY chat_id, message_seq, position`

	var rows []attachmentRow
	if err := r.db.SelectContext(ctx, &rows, query, chats, seqs); err != nil {
		op.Failed(err).Int("messages", len(keys)).Msg("failed to list message attachments")
		return nil, fmt.Errorf("failed to list message attachments: %w", err)
	}

	return attachments(rows), nil
}

// ListExpired возвращает до limit неотправленных просроченных вложений, начиная
// с самых старых.
func (r *AttachmentRepository) ListExpired(ctx context.Context, now time.Time, limit int) ([]domain.Attachment, error) {
	query := `SELECT ` + attachmentColumns + `
		FROM chat_attachments
		WHERE message_seq IS NULL AND expires_at <= $1
		ORDER BY expires_at
		LIMIT $2`

	var rows []attachmentRow
	if err := r.db.SelectContext(ctx, &rows, query, now, limit); err != nil {
		logger.NewLogOp(ctx, log, "ListExpired").Failed(err).Msg("failed to list expired attachments")
		return nil, fmt.Errorf("failed to list expired attachments: %w", err)
	}

	return attachments(rows), nil
}

// DeleteExpired удаляет вложения из ids, если они всё ещё не отправлены и
// просрочены: файлы сервис удалил до этого.
func (r *AttachmentRepository) DeleteExpired(ctx context.Context, ids []uuid.UUID, now time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx, `
		DELETE FROM chat_attachments
		WHERE id = ANY($1::uuid[]) AND message_seq IS NULL AND expires_at <= $2`, uuidStrings(ids), now)
	if err != nil {
		logger.NewLogOp(ctx, log, "DeleteExpired").Failed(err).Msg("failed to delete expired attachments")
		return 0, fmt.Errorf("failed to delete expired attachments: %w", err)
	}

	deleted, _ := res.RowsAffected()
	return deleted, nil
}

// attachments переводит строки в доменные модели.
func attachments(rows []attachmentRow) []domain.Attachment {
	result := make([]domain.Attachment, 0, len(rows))
	for i := range rows {
		result = append(result, rows[i].toDomain())
	}
	return result
}

// uuidStrings переводит идентификаторы в строки для параметра uuid[].
func uuidStrings(ids []uuid.UUID) []string {
	result := make([]string, 0, len(ids))
	for _, id := range ids {
		result = append(result, id.String())
	}
	return result
}
