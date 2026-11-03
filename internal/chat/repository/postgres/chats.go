// Package postgres реализует хранилища модуля чатов поверх PostgreSQL.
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
	"github.com/jmoiron/sqlx"
)

// Соответствие интерфейсу проверяется на этапе компиляции.
var _ repository.ChatRepository = (*ChatRepository)(nil)

var log = logger.ComponentLogger("chat.repository")

// setLockTimeout ограничивает ожидание чужой блокировки: ждущая транзакция
// держит соединение пула, а их всего 25.
const setLockTimeout = `SET LOCAL lock_timeout = '5s'`

// summaryColumns - чат и последнее неудалённое сообщение. Перед ними в запросе
// должны стоять столбцы last_read_seq и unread_count.
const summaryColumns = `c.id, c.kind, c.scope_key, c.title, c.write_policy, c.last_seq,
	c.last_message_at, c.created_at,
	lm.seq AS lm_seq, lm.client_id AS lm_client_id, lm.sender_id AS lm_sender_id,
	lm.sender_name AS lm_sender_name, lm.content AS lm_content, lm.created_at AS lm_created_at`

// lastMessageJoin подтягивает последнее неудалённое сообщение чата.
const lastMessageJoin = `
	LEFT JOIN LATERAL (
		SELECT seq, client_id, sender_id, sender_name, content, created_at
		FROM chat_messages
		WHERE chat_id = c.id AND deleted_at IS NULL
		ORDER BY seq DESC
		LIMIT 1
	) lm ON true`

// summaryOrder - сначала чаты с недавней активностью, без сообщений - по названию.
const summaryOrder = `ORDER BY c.last_message_at DESC NULLS LAST, c.title`

// summaryRow - строка списка чатов. Доменная модель про db не знает.
type summaryRow struct {
	ID            uuid.UUID      `db:"id"`
	Kind          string         `db:"kind"`
	ScopeKey      string         `db:"scope_key"`
	Title         string         `db:"title"`
	WritePolicy   string         `db:"write_policy"`
	LastSeq       int64          `db:"last_seq"`
	LastMessageAt sql.NullTime   `db:"last_message_at"`
	CreatedAt     time.Time      `db:"created_at"`
	LastReadSeq   int64          `db:"last_read_seq"`
	UnreadCount   int64          `db:"unread_count"`
	MsgSeq        sql.NullInt64  `db:"lm_seq"`
	MsgClientID   uuid.NullUUID  `db:"lm_client_id"`
	MsgSenderID   sql.NullString `db:"lm_sender_id"`
	MsgSenderName sql.NullString `db:"lm_sender_name"`
	MsgContent    sql.NullString `db:"lm_content"`
	MsgCreatedAt  sql.NullTime   `db:"lm_created_at"`
}

// toDomain переводит строку в доменную модель.
func (r *summaryRow) toDomain() domain.ChatSummary {
	summary := domain.ChatSummary{
		Chat: domain.Chat{
			ID:            r.ID,
			Kind:          r.Kind,
			ScopeKey:      r.ScopeKey,
			Title:         r.Title,
			WritePolicy:   r.WritePolicy,
			LastSeq:       r.LastSeq,
			LastMessageAt: r.LastMessageAt.Time,
			CreatedAt:     r.CreatedAt,
		},
		LastReadSeq: r.LastReadSeq,
		UnreadCount: r.UnreadCount,
	}

	if r.MsgSeq.Valid {
		summary.LastMessage = &domain.Message{
			ChatID:     r.ID,
			Seq:        r.MsgSeq.Int64,
			ClientID:   r.MsgClientID.UUID,
			SenderID:   r.MsgSenderID.String,
			SenderName: r.MsgSenderName.String,
			Content:    r.MsgContent.String,
			CreatedAt:  r.MsgCreatedAt.Time,
		}
	}

	return summary
}

// ChatRepository хранит чаты и их участников в PostgreSQL.
type ChatRepository struct {
	db *sqlx.DB
}

// NewChatRepository создаёт хранилище чатов поверх клиента PostgreSQL.
func NewChatRepository(db *sqlx.DB) *ChatRepository {
	return &ChatRepository{db: db}
}

// SyncMembers переносит снимок групп пользователя в состав стандартных чатов
// одной транзакцией. Строка chat_member_syncs служит замком на пользователя:
// синхронизации одного пользователя идут друг за другом, а снимок не новее
// применённого не проходит условие upsert, поэтому два устройства с разными
// снимками не перетирают друг другу членство и отметки прочтения.
func (r *ChatRepository) SyncMembers(ctx context.Context, sync *domain.MemberSync) (domain.SyncResult, error) {
	op := logger.NewLogOp(ctx, log, "SyncMembers")

	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		op.Failed(err).Msg("failed to begin transaction")
		return domain.SyncResult{}, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, setLockTimeout); err != nil {
		return domain.SyncResult{}, fmt.Errorf("failed to set lock timeout: %w", err)
	}

	// 1. Замок и проверка свежести снимка
	claim := `
		INSERT INTO chat_member_syncs (user_id, groups_at, scope_hash, synced_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id) DO UPDATE SET
			groups_at = EXCLUDED.groups_at,
			scope_hash = EXCLUDED.scope_hash,
			synced_at = EXCLUDED.synced_at
		WHERE chat_member_syncs.groups_at < EXCLUDED.groups_at
			OR (chat_member_syncs.groups_at = EXCLUDED.groups_at
				AND chat_member_syncs.scope_hash <> EXCLUDED.scope_hash)
		RETURNING user_id`
	var claimed string
	err = tx.GetContext(ctx, &claimed, claim, sync.UserID, snapshotTime(sync.GroupsAt), sync.ScopeHash, sync.SyncedAt)
	if errors.Is(err, sql.ErrNoRows) {
		op.Debug().Str("user_id", sync.UserID).Msg("snapshot is not newer than applied, sync skipped")
		return domain.SyncResult{}, nil
	}
	if err != nil {
		op.Failed(err).Str("user_id", sync.UserID).Msg("failed to claim member sync")
		return domain.SyncResult{}, fmt.Errorf("failed to claim member sync: %w", err)
	}

	// 2. Недостающие чаты. Specs отсортированы по ключу: параллельные
	// синхронизации разных пользователей берут блокировки в одном порядке
	keys := make([]string, 0, len(sync.Specs))
	for _, spec := range sync.Specs {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO chats (id, kind, scope_key, title, write_policy, created_at)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (scope_key) DO NOTHING`,
			uuid.New(), spec.Kind, spec.ScopeKey, spec.Title, spec.WritePolicy, sync.SyncedAt)
		if err != nil {
			op.Failed(err).Str("scope_key", spec.ScopeKey).Msg("failed to create chat")
			return domain.SyncResult{}, fmt.Errorf("failed to create chat %s: %w", spec.ScopeKey, err)
		}
		keys = append(keys, spec.ScopeKey)
	}

	var desired []uuid.UUID
	if err := tx.SelectContext(ctx, &desired,
		`SELECT id FROM chats WHERE scope_key = ANY($1) ORDER BY scope_key`, keys); err != nil {
		op.Failed(err).Msg("failed to find chats")
		return domain.SyncResult{}, fmt.Errorf("failed to find chats: %w", err)
	}

	// 3. Текущее членство в чатах, которыми управляет синхронизация
	var current []uuid.UUID
	err = tx.SelectContext(ctx, &current, `
		SELECT m.chat_id
		FROM chat_members m
		JOIN chats c ON c.id = m.chat_id
		WHERE m.user_id = $1 AND c.kind = ANY($2)`, sync.UserID, domain.SyncedKinds)
	if err != nil {
		op.Failed(err).Str("user_id", sync.UserID).Msg("failed to list memberships")
		return domain.SyncResult{}, fmt.Errorf("failed to list memberships: %w", err)
	}

	// 4. Вступление: отметка прочтения - последнее сообщение, история чата не
	// считается непрочитанной
	var joined int
	for _, chatID := range desired {
		if slices.Contains(current, chatID) {
			continue
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO chat_members (chat_id, user_id, user_name, user_role, last_read_seq, joined_at)
			SELECT id, $2, $3, $4, last_seq, $5 FROM chats WHERE id = $1
			ON CONFLICT (chat_id, user_id) DO NOTHING`,
			chatID, sync.UserID, sync.UserName, sync.UserRole, sync.SyncedAt)
		if err != nil {
			op.Failed(err).Str("user_id", sync.UserID).Msg("failed to join chat")
			return domain.SyncResult{}, fmt.Errorf("failed to join chat: %w", err)
		}
		joined++
	}

	// 5. Выход из чатов, которые снимку больше не полагаются
	var left []string
	for _, chatID := range current {
		if !slices.Contains(desired, chatID) {
			left = append(left, chatID.String())
		}
	}
	if len(left) > 0 {
		_, err := tx.ExecContext(ctx,
			`DELETE FROM chat_members WHERE user_id = $1 AND chat_id = ANY($2::uuid[])`, sync.UserID, left)
		if err != nil {
			op.Failed(err).Str("user_id", sync.UserID).Msg("failed to leave chats")
			return domain.SyncResult{}, fmt.Errorf("failed to leave chats: %w", err)
		}
	}

	// 6. Имя и роль во всех чатах пользователя - из того же снимка
	_, err = tx.ExecContext(ctx, `
		UPDATE chat_members SET user_name = $2, user_role = $3
		WHERE user_id = $1 AND (user_name <> $2 OR user_role <> $3)`,
		sync.UserID, sync.UserName, sync.UserRole)
	if err != nil {
		op.Failed(err).Str("user_id", sync.UserID).Msg("failed to update member name")
		return domain.SyncResult{}, fmt.Errorf("failed to update member name: %w", err)
	}

	if err := tx.Commit(); err != nil {
		op.Failed(err).Msg("failed to commit member sync")
		return domain.SyncResult{}, fmt.Errorf("failed to commit member sync: %w", err)
	}

	op.Debug().Str("user_id", sync.UserID).Int("joined", joined).Int("left", len(left)).
		Msg("chat members synced")

	return domain.SyncResult{Applied: true, Changed: joined > 0 || len(left) > 0}, nil
}

// ListByMember возвращает чаты пользователя с отметкой прочтения, числом
// непрочитанных и последним сообщением. Удалённые не считаются ни там, ни там.
func (r *ChatRepository) ListByMember(ctx context.Context, userID string) ([]domain.ChatSummary, error) {
	op := logger.NewLogOp(ctx, log, "ListByMember")

	query := `SELECT m.last_read_seq,
		(SELECT count(*) FROM chat_messages um
			WHERE um.chat_id = c.id AND um.seq > m.last_read_seq AND um.deleted_at IS NULL) AS unread_count,
		` + summaryColumns + `
		FROM chat_members m
		JOIN chats c ON c.id = m.chat_id` + lastMessageJoin + `
		WHERE m.user_id = $1
		` + summaryOrder

	var rows []summaryRow
	if err := r.db.SelectContext(ctx, &rows, query, userID); err != nil {
		op.Failed(err).Str("user_id", userID).Msg("failed to list member chats")
		return nil, fmt.Errorf("failed to list member chats: %w", err)
	}

	return summaries(rows), nil
}

// ListAll возвращает все чаты. Администратор не участник, непрочитанных у него
// нет, поэтому отметка прочтения равна последнему сообщению.
func (r *ChatRepository) ListAll(ctx context.Context) ([]domain.ChatSummary, error) {
	op := logger.NewLogOp(ctx, log, "ListAll")

	query := `SELECT c.last_seq AS last_read_seq, 0 AS unread_count, ` + summaryColumns + `
		FROM chats c` + lastMessageJoin + `
		` + summaryOrder

	var rows []summaryRow
	if err := r.db.SelectContext(ctx, &rows, query); err != nil {
		op.Failed(err).Msg("failed to list all chats")
		return nil, fmt.Errorf("failed to list all chats: %w", err)
	}

	return summaries(rows), nil
}

// accessRow - чат и участие в нём пользователя.
type accessRow struct {
	ID            uuid.UUID    `db:"id"`
	Kind          string       `db:"kind"`
	ScopeKey      string       `db:"scope_key"`
	Title         string       `db:"title"`
	WritePolicy   string       `db:"write_policy"`
	LastSeq       int64        `db:"last_seq"`
	LastMessageAt sql.NullTime `db:"last_message_at"`
	CreatedAt     time.Time    `db:"created_at"`
	Member        bool         `db:"member"`
}

// FindAccess возвращает чат и участие в нём пользователя.
func (r *ChatRepository) FindAccess(ctx context.Context, chatID uuid.UUID, userID string) (*domain.ChatAccess, error) {
	op := logger.NewLogOp(ctx, log, "FindAccess")

	query := `
		SELECT c.id, c.kind, c.scope_key, c.title, c.write_policy, c.last_seq, c.last_message_at,
			c.created_at, m.user_id IS NOT NULL AS member
		FROM chats c
		LEFT JOIN chat_members m ON m.chat_id = c.id AND m.user_id = $2
		WHERE c.id = $1`

	var row accessRow
	if err := r.db.GetContext(ctx, &row, query, chatID, userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrChatNotFound
		}
		op.Failed(err).Str("chat_id", chatID.String()).Msg("failed to find chat")
		return nil, fmt.Errorf("failed to find chat: %w", err)
	}

	return &domain.ChatAccess{
		Chat: domain.Chat{
			ID:            row.ID,
			Kind:          row.Kind,
			ScopeKey:      row.ScopeKey,
			Title:         row.Title,
			WritePolicy:   row.WritePolicy,
			LastSeq:       row.LastSeq,
			LastMessageAt: row.LastMessageAt.Time,
			CreatedAt:     row.CreatedAt,
		},
		Member: row.Member,
	}, nil
}

// cursorRow - последний номер сообщения чата.
type cursorRow struct {
	ChatID  uuid.UUID `db:"id"`
	LastSeq int64     `db:"last_seq"`
}

// Cursors возвращает последние номера чатов пользователя или всех чатов.
func (r *ChatRepository) Cursors(ctx context.Context, userID string, all bool) ([]domain.ChatCursor, error) {
	op := logger.NewLogOp(ctx, log, "Cursors")

	var (
		rows []cursorRow
		err  error
	)
	if all {
		err = r.db.SelectContext(ctx, &rows, `SELECT id, last_seq FROM chats`)
	} else {
		err = r.db.SelectContext(ctx, &rows, `
			SELECT c.id, c.last_seq
			FROM chat_members m
			JOIN chats c ON c.id = m.chat_id
			WHERE m.user_id = $1`, userID)
	}
	if err != nil {
		op.Failed(err).Str("user_id", userID).Msg("failed to read chat cursors")
		return nil, fmt.Errorf("failed to read chat cursors: %w", err)
	}

	cursors := make([]domain.ChatCursor, 0, len(rows))
	for _, row := range rows {
		cursors = append(cursors, domain.ChatCursor{ChatID: row.ChatID, LastSeq: row.LastSeq})
	}

	return cursors, nil
}

// MemberIDs возвращает логины участников чата.
func (r *ChatRepository) MemberIDs(ctx context.Context, chatID uuid.UUID) ([]string, error) {
	var ids []string
	if err := r.db.SelectContext(ctx, &ids, `SELECT user_id FROM chat_members WHERE chat_id = $1`, chatID); err != nil {
		logger.NewLogOp(ctx, log, "MemberIDs").Failed(err).Str("chat_id", chatID.String()).
			Msg("failed to list chat members")
		return nil, fmt.Errorf("failed to list chat members: %w", err)
	}

	return ids, nil
}

// memberRow - участник в списке участников.
type memberRow struct {
	UserID   string `db:"user_id"`
	UserName string `db:"user_name"`
	UserRole string `db:"user_role"`
}

// Members возвращает участников чата по имени.
func (r *ChatRepository) Members(ctx context.Context, chatID uuid.UUID) ([]domain.Member, error) {
	var rows []memberRow
	err := r.db.SelectContext(ctx, &rows, `
		SELECT user_id, user_name, user_role
		FROM chat_members
		WHERE chat_id = $1
		ORDER BY user_name, user_id`, chatID)
	if err != nil {
		logger.NewLogOp(ctx, log, "Members").Failed(err).Str("chat_id", chatID.String()).
			Msg("failed to list chat members")
		return nil, fmt.Errorf("failed to list chat members: %w", err)
	}

	members := make([]domain.Member, 0, len(rows))
	for _, row := range rows {
		members = append(members, domain.Member{UserID: row.UserID, UserName: row.UserName, UserRole: row.UserRole})
	}

	return members, nil
}

// MarkRead сдвигает отметку прочтения участника вперёд одним запросом:
// только растёт и не уходит за последнее сообщение, иначе непрочитанные
// стали бы отрицательными.
func (r *ChatRepository) MarkRead(ctx context.Context, chatID uuid.UUID, userID string, seq int64) (int64, bool, error) {
	var read int64
	err := r.db.GetContext(ctx, &read, `
		UPDATE chat_members m
		SET last_read_seq = LEAST($3, c.last_seq)
		FROM chats c
		WHERE c.id = m.chat_id AND m.chat_id = $1 AND m.user_id = $2
			AND m.last_read_seq < LEAST($3, c.last_seq)
		RETURNING m.last_read_seq`, chatID, userID, seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		logger.NewLogOp(ctx, log, "MarkRead").Failed(err).Str("chat_id", chatID.String()).
			Msg("failed to mark chat read")
		return 0, false, fmt.Errorf("failed to mark chat read: %w", err)
	}

	return read, true, nil
}

// summaries переводит строки списка в доменные модели.
func summaries(rows []summaryRow) []domain.ChatSummary {
	result := make([]domain.ChatSummary, 0, len(rows))
	for i := range rows {
		result = append(result, rows[i].toDomain())
	}
	return result
}

// snapshotTime переводит время снимка в значение колонки: токены без времени
// снимка считаются самыми старыми и не перетирают применённый снимок.
func snapshotTime(groupsAt time.Time) time.Time {
	if groupsAt.IsZero() {
		return time.Unix(0, 0).UTC()
	}
	return groupsAt.UTC()
}
