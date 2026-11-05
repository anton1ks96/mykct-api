package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/internal/redmine/repository"
	pgdb "github.com/anton1ks96/mykct-api/pkg/database/postgres"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	"github.com/jmoiron/sqlx"
)

// Соответствие интерфейсам проверяется на этапе компиляции.
var (
	_ repository.Notifications = (*NotificationRepository)(nil)
	_ pgdb.ExpiryCleaner       = (*NotificationRepository)(nil)
)

// notificationColumns - колонки события для SELECT.
const notificationColumns = `user_id, event_key, kind, issue_id, journal_id, title, body,
	occurred_at, send_at, expires_at`

// notificationRow - строка таблицы redmine_notifications.
type notificationRow struct {
	UserID     string        `db:"user_id"`
	Key        string        `db:"event_key"`
	Kind       string        `db:"kind"`
	IssueID    int64         `db:"issue_id"`
	JournalID  sql.NullInt64 `db:"journal_id"`
	Title      string        `db:"title"`
	Body       string        `db:"body"`
	OccurredAt time.Time     `db:"occurred_at"`
	SendAt     time.Time     `db:"send_at"`
	ExpiresAt  time.Time     `db:"expires_at"`
}

// toDomain переводит строку в доменную модель.
func (r *notificationRow) toDomain() domain.Notification {
	return domain.Notification{
		UserID:     r.UserID,
		Key:        r.Key,
		Kind:       r.Kind,
		IssueID:    r.IssueID,
		JournalID:  r.JournalID.Int64,
		Title:      r.Title,
		Body:       r.Body,
		OccurredAt: r.OccurredAt.UTC(),
		SendAt:     r.SendAt.UTC(),
		ExpiresAt:  r.ExpiresAt.UTC(),
	}
}

// NotificationRepository хранит очередь push о задачах в PostgreSQL.
type NotificationRepository struct {
	db *sqlx.DB
}

// NewNotificationRepository создаёт репозиторий очереди.
func NewNotificationRepository(db *sqlx.DB) *NotificationRepository {
	return &NotificationRepository{db: db}
}

// Add кладёт события одной транзакцией. Ключ уже известного события не даёт
// второй строки: так повторный разбор окна и второй инстанс не задваивают push.
func (r *NotificationRepository) Add(ctx context.Context, items []domain.Notification) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}

	op := logger.NewLogOp(ctx, log, "Add")

	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		op.Failed(err).Msg("failed to begin notifications transaction")
		return 0, fmt.Errorf("failed to begin notifications transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	added := 0
	for _, n := range items {
		journalID := sql.NullInt64{Int64: n.JournalID, Valid: n.JournalID != 0}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO redmine_notifications (user_id, event_key, kind, issue_id, journal_id, title, body,
				occurred_at, send_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (user_id, event_key) DO NOTHING`,
			n.UserID, n.Key, n.Kind, n.IssueID, journalID, n.Title, n.Body, n.OccurredAt, n.SendAt, n.ExpiresAt)
		if err != nil {
			op.Failed(err).Str("user_id", n.UserID).Msg("failed to add redmine notification")
			return 0, fmt.Errorf("failed to add redmine notification: %w", err)
		}
		if affected, _ := res.RowsAffected(); affected == 1 {
			added++
		}
	}

	if err := tx.Commit(); err != nil {
		op.Failed(err).Msg("failed to commit notifications")
		return 0, fmt.Errorf("failed to commit notifications: %w", err)
	}

	return added, nil
}

// Due возвращает события к отправке, старые по сроку - первыми. Свежесть - по сроку
// отправки: напоминание с задержкой не стареет раньше, чем подойдёт его время.
func (r *NotificationRepository) Due(ctx context.Context, now, notBefore time.Time, limit int) ([]domain.Notification, error) {
	op := logger.NewLogOp(ctx, log, "Due")

	var rows []notificationRow
	err := r.db.SelectContext(ctx, &rows, `SELECT `+notificationColumns+` FROM redmine_notifications
		WHERE sent_at IS NULL AND send_at <= $1 AND send_at >= $2
		ORDER BY send_at LIMIT $3`, now, notBefore, limit)
	if err != nil {
		op.Failed(err).Msg("failed to list due redmine notifications")
		return nil, fmt.Errorf("failed to list due redmine notifications: %w", err)
	}

	items := make([]domain.Notification, 0, len(rows))
	for i := range rows {
		items = append(items, rows[i].toDomain())
	}

	return items, nil
}

// Claim отмечает событие отправленным до отправки: отправляет тот, кто отметил.
// Сбой FCM после отметки теряет push, зато дублей не бывает.
func (r *NotificationRepository) Claim(ctx context.Context, userID, key string, at time.Time) (bool, error) {
	op := logger.NewLogOp(ctx, log, "Claim")

	res, err := r.db.ExecContext(ctx, `UPDATE redmine_notifications SET sent_at = $3
		WHERE user_id = $1 AND event_key = $2 AND sent_at IS NULL`, userID, key, at)
	if err != nil {
		op.Failed(err).Str("user_id", userID).Msg("failed to claim redmine notification")
		return false, fmt.Errorf("failed to claim redmine notification: %w", err)
	}

	claimed, _ := res.RowsAffected()

	return claimed == 1, nil
}

// DeleteExpired удаляет отжившие события: их ключи больше не нужны для защиты от дублей.
func (r *NotificationRepository) DeleteExpired(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM redmine_notifications WHERE expires_at <= $1`, time.Now())
	if err != nil {
		logger.NewLogOp(ctx, log, "DeleteExpired").Failed(err).Msg("failed to delete expired redmine notifications")
		return 0, fmt.Errorf("failed to delete expired redmine notifications: %w", err)
	}

	deleted, _ := res.RowsAffected()

	return deleted, nil
}
