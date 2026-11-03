package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/repository"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jmoiron/sqlx"
)

// Соответствие интерфейсу проверяется на этапе компиляции.
var _ repository.MessageRepository = (*MessageRepository)(nil)

// uniqueViolation - код ошибки PostgreSQL о нарушении уникальности.
const uniqueViolation = "23505"

// messageColumns - колонки сообщения для SELECT. Текст удалённого наружу не
// уходит, поэтому из базы его и не достаём.
const messageColumns = `chat_id, seq, client_id, sender_id, sender_name,
	CASE WHEN deleted_at IS NULL THEN content ELSE '' END AS content, created_at, deleted_at`

// messageRow - строка таблицы chat_messages. Доменная модель про db не знает.
type messageRow struct {
	ChatID     uuid.UUID    `db:"chat_id"`
	Seq        int64        `db:"seq"`
	ClientID   uuid.UUID    `db:"client_id"`
	SenderID   string       `db:"sender_id"`
	SenderName string       `db:"sender_name"`
	Content    string       `db:"content"`
	CreatedAt  time.Time    `db:"created_at"`
	DeletedAt  sql.NullTime `db:"deleted_at"`
}

// toDomain переводит строку в доменную модель.
func (r *messageRow) toDomain() *domain.Message {
	return &domain.Message{
		ChatID:     r.ChatID,
		Seq:        r.Seq,
		ClientID:   r.ClientID,
		SenderID:   r.SenderID,
		SenderName: r.SenderName,
		Content:    r.Content,
		CreatedAt:  r.CreatedAt,
		DeletedAt:  r.DeletedAt.Time,
	}
}

// MessageRepository хранит сообщения чатов в PostgreSQL.
type MessageRepository struct {
	db *sqlx.DB
}

// NewMessageRepository создаёт хранилище сообщений поверх клиента PostgreSQL.
func NewMessageRepository(db *sqlx.DB) *MessageRepository {
	return &MessageRepository{db: db}
}

// Create добавляет сообщение со следующим номером чата. Номер берётся под
// блокировкой строки чата, поэтому идёт без дыр и в порядке коммита: читатель
// не увидит N+1 раньше N. Поиск повтора - отдельный оператор после блокировки:
// в READ COMMITTED он видит сообщение, закоммиченное тем, кого ждали.
func (r *MessageRepository) Create(ctx context.Context, msg *domain.Message, attachmentIDs []uuid.UUID) (*domain.Message, bool, error) {
	op := logger.NewLogOp(ctx, log, "Create")

	created, isNew, err := r.create(ctx, msg, attachmentIDs)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		// Страховка: повтор, проскочивший мимо блокировки, отдаёт уже созданное
		existing, findErr := r.findByClientID(ctx, r.db, msg.ChatID, msg.SenderID, msg.ClientID)
		if findErr != nil {
			op.Failed(findErr).Str("chat_id", msg.ChatID.String()).Msg("failed to read duplicate message")
			return nil, false, findErr
		}
		return existing, false, nil
	}
	if errors.Is(err, domain.ErrAttachmentNotUploaded) {
		op.Warn().Str("chat_id", msg.ChatID.String()).Msg("attachments are not ready, message rejected")
		return nil, false, err
	}
	if err != nil {
		op.Failed(err).Str("chat_id", msg.ChatID.String()).Msg("failed to create message")
		return nil, false, err
	}

	op.Debug().Str("chat_id", msg.ChatID.String()).Int64("seq", created.Seq).Bool("new", isNew).
		Msg("message stored")

	return created, isNew, nil
}

// create - транзакция отправки без разбора ошибок.
func (r *MessageRepository) create(ctx context.Context, msg *domain.Message, attachmentIDs []uuid.UUID) (*domain.Message, bool, error) {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, false, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, setLockTimeout); err != nil {
		return nil, false, fmt.Errorf("failed to set lock timeout: %w", err)
	}

	// 1. Блокировка строки чата. NO KEY UPDATE не мешает проверкам внешних
	// ключей у вставок участников и сообщений
	var lastSeq int64
	err = tx.GetContext(ctx, &lastSeq, `SELECT last_seq FROM chats WHERE id = $1 FOR NO KEY UPDATE`, msg.ChatID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, domain.ErrChatNotFound
	}
	if err != nil {
		return nil, false, fmt.Errorf("failed to lock chat: %w", err)
	}

	// 2. Повтор отправки
	existing, err := r.findByClientID(ctx, tx, msg.ChatID, msg.SenderID, msg.ClientID)
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, domain.ErrMessageNotFound) {
		return nil, false, err
	}

	// 3. Номер и вставка
	created := *msg
	created.Seq = lastSeq + 1

	if _, err := tx.ExecContext(ctx, `UPDATE chats SET last_seq = $2, last_message_at = $3 WHERE id = $1`,
		created.ChatID, created.Seq, created.CreatedAt); err != nil {
		return nil, false, fmt.Errorf("failed to advance chat seq: %w", err)
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO chat_messages (chat_id, seq, client_id, sender_id, sender_name, content, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		created.ChatID, created.Seq, created.ClientID, created.SenderID, created.SenderName,
		created.Content, created.CreatedAt)
	if err != nil {
		return nil, false, fmt.Errorf("failed to insert message: %w", err)
	}

	// 4. Вложения: только свои, этого чата, проверенные, ещё не отправленные и
	// не просроченные. Не прикрепилось хоть одно - откат вместе с номером
	if len(attachmentIDs) > 0 {
		res, err := tx.ExecContext(ctx, `
			UPDATE chat_attachments a
			SET message_seq = $3, position = ids.ord, expires_at = NULL
			FROM unnest($4::uuid[]) WITH ORDINALITY AS ids(id, ord)
			WHERE a.id = ids.id AND a.chat_id = $1 AND a.uploader_id = $2
				AND a.status = $5 AND a.message_seq IS NULL AND a.expires_at > $6`,
			created.ChatID, created.SenderID, created.Seq, uuidStrings(attachmentIDs), domain.AttachmentReady,
			created.CreatedAt)
		if err != nil {
			return nil, false, fmt.Errorf("failed to attach files: %w", err)
		}
		if attached, _ := res.RowsAffected(); attached != int64(len(attachmentIDs)) {
			return nil, false, domain.ErrAttachmentNotUploaded
		}
	}

	// 5. Своё сообщение отправитель уже прочитал
	_, err = tx.ExecContext(ctx, `
		UPDATE chat_members SET last_read_seq = GREATEST(last_read_seq, $3)
		WHERE chat_id = $1 AND user_id = $2`, created.ChatID, created.SenderID, created.Seq)
	if err != nil {
		return nil, false, fmt.Errorf("failed to mark own message read: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("failed to commit message: %w", err)
	}

	return &created, true, nil
}

// FindByClientID возвращает уже отправленное сообщение по ключу идемпотентности.
func (r *MessageRepository) FindByClientID(ctx context.Context, chatID uuid.UUID, senderID string, clientID uuid.UUID) (*domain.Message, error) {
	msg, err := r.findByClientID(ctx, r.db, chatID, senderID, clientID)
	if err != nil && !errors.Is(err, domain.ErrMessageNotFound) {
		logger.NewLogOp(ctx, log, "FindByClientID").Failed(err).Str("chat_id", chatID.String()).
			Msg("failed to find message by client id")
	}
	return msg, err
}

// findByClientID ищет сообщение по ключу идемпотентности в базе или транзакции.
func (r *MessageRepository) findByClientID(ctx context.Context, q sqlx.QueryerContext, chatID uuid.UUID, senderID string, clientID uuid.UUID) (*domain.Message, error) {
	query := `SELECT ` + messageColumns + `
		FROM chat_messages
		WHERE chat_id = $1 AND sender_id = $2 AND client_id = $3`

	var row messageRow
	if err := sqlx.GetContext(ctx, q, &row, query, chatID, senderID, clientID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrMessageNotFound
		}
		return nil, fmt.Errorf("failed to find message by client id: %w", err)
	}

	return row.toDomain(), nil
}

// List возвращает страницу истории по возрастанию seq. Берётся на одну строку
// больше лимита: по ней видно, есть ли ещё.
func (r *MessageRepository) List(ctx context.Context, chatID uuid.UUID, q domain.MessageQuery) (*domain.MessagePage, error) {
	op := logger.NewLogOp(ctx, log, "List")

	var (
		query string
		args  []any
	)
	switch {
	case q.AfterSeq != nil:
		query = `SELECT ` + messageColumns + ` FROM chat_messages
			WHERE chat_id = $1 AND seq > $2 ORDER BY seq ASC LIMIT $3`
		args = []any{chatID, *q.AfterSeq, q.Limit + 1}
	case q.BeforeSeq > 0:
		query = `SELECT ` + messageColumns + ` FROM chat_messages
			WHERE chat_id = $1 AND seq < $2 ORDER BY seq DESC LIMIT $3`
		args = []any{chatID, q.BeforeSeq, q.Limit + 1}
	default:
		query = `SELECT ` + messageColumns + ` FROM chat_messages
			WHERE chat_id = $1 ORDER BY seq DESC LIMIT $2`
		args = []any{chatID, q.Limit + 1}
	}

	var rows []messageRow
	if err := r.db.SelectContext(ctx, &rows, query, args...); err != nil {
		op.Failed(err).Str("chat_id", chatID.String()).Msg("failed to list messages")
		return nil, fmt.Errorf("failed to list messages: %w", err)
	}

	page := &domain.MessagePage{HasMore: len(rows) > q.Limit}
	if page.HasMore {
		rows = rows[:q.Limit]
	}
	if q.AfterSeq == nil {
		slices.Reverse(rows)
	}

	page.Messages = make([]domain.Message, 0, len(rows))
	for i := range rows {
		page.Messages = append(page.Messages, *rows[i].toDomain())
	}

	return page, nil
}

// MarkDeleted помечает сообщение удалённым. Текст остаётся в базе для разбора
// жалоб, наружу он больше не уходит.
func (r *MessageRepository) MarkDeleted(ctx context.Context, chatID uuid.UUID, seq int64, by string, at time.Time) (bool, error) {
	op := logger.NewLogOp(ctx, log, "MarkDeleted")

	res, err := r.db.ExecContext(ctx, `
		UPDATE chat_messages SET deleted_at = $3, deleted_by = $4
		WHERE chat_id = $1 AND seq = $2 AND deleted_at IS NULL`, chatID, seq, at, by)
	if err != nil {
		op.Failed(err).Str("chat_id", chatID.String()).Int64("seq", seq).Msg("failed to delete message")
		return false, fmt.Errorf("failed to delete message: %w", err)
	}

	if deleted, _ := res.RowsAffected(); deleted == 1 {
		op.Info().Str("chat_id", chatID.String()).Int64("seq", seq).Str("by", by).Msg("message deleted")
		return true, nil
	}

	var exists bool
	if err := r.db.GetContext(ctx, &exists,
		`SELECT EXISTS (SELECT 1 FROM chat_messages WHERE chat_id = $1 AND seq = $2)`, chatID, seq); err != nil {
		op.Failed(err).Str("chat_id", chatID.String()).Msg("failed to check message")
		return false, fmt.Errorf("failed to check message: %w", err)
	}
	if !exists {
		return false, domain.ErrMessageNotFound
	}

	return false, nil
}
