// Package postgres реализует хранилища модуля Redmine в PostgreSQL: привязки
// пользователей и очередь уведомлений.
package postgres

import (
	"context"
	"database/sql"
	"errors"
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
	_ repository.Accounts = (*AccountRepository)(nil)
	_ pgdb.ExpiryCleaner  = (*AccountRepository)(nil)
)

var log = logger.ComponentLogger("redmine.repository")

// accountColumns - колонки привязки для SELECT.
const accountColumns = `user_id, redmine_user_id, redmine_name, api_key, state, poll_cursor,
	verified_at, due_checked_on, linked_at, expires_at`

// accountRow - строка таблицы redmine_accounts.
type accountRow struct {
	UserID        string       `db:"user_id"`
	RedmineUserID int64        `db:"redmine_user_id"`
	RedmineName   string       `db:"redmine_name"`
	APIKey        []byte       `db:"api_key"`
	State         string       `db:"state"`
	PollCursor    time.Time    `db:"poll_cursor"`
	VerifiedAt    time.Time    `db:"verified_at"`
	DueCheckedOn  sql.NullTime `db:"due_checked_on"`
	LinkedAt      time.Time    `db:"linked_at"`
	ExpiresAt     time.Time    `db:"expires_at"`
}

// toDomain переводит строку в доменную модель; ключ остаётся зашифрованным.
func (r *accountRow) toDomain() *domain.Account {
	account := &domain.Account{
		UserID:        r.UserID,
		RedmineUserID: r.RedmineUserID,
		RedmineName:   r.RedmineName,
		SealedKey:     r.APIKey,
		State:         r.State,
		PollCursor:    r.PollCursor.UTC(),
		VerifiedAt:    r.VerifiedAt.UTC(),
		LinkedAt:      r.LinkedAt.UTC(),
		ExpiresAt:     r.ExpiresAt.UTC(),
	}
	if r.DueCheckedOn.Valid {
		account.DueCheckedOn = r.DueCheckedOn.Time.Format(time.DateOnly)
	}
	return account
}

// AccountRepository хранит привязки к Redmine в PostgreSQL.
type AccountRepository struct {
	db *sqlx.DB
}

// NewAccountRepository создаёт репозиторий привязок.
func NewAccountRepository(db *sqlx.DB) *AccountRepository {
	return &AccountRepository{db: db}
}

// Upsert сохраняет привязку. Активная привязка того же пользователя Redmine
// сохраняет курсор и отметку о сроках: иначе повторный вход терял бы события.
func (r *AccountRepository) Upsert(ctx context.Context, account *domain.Account) error {
	op := logger.NewLogOp(ctx, log, "Upsert")

	query := `
		INSERT INTO redmine_accounts (user_id, redmine_user_id, redmine_name, api_key, state,
			poll_cursor, verified_at, due_checked_on, linked_at, expires_at)
		VALUES ($1, $2, $3, $4, 'active', $5, $6, NULL, $7, $8)
		ON CONFLICT (user_id) DO UPDATE SET
			poll_cursor = CASE
				WHEN redmine_accounts.state = 'active' AND redmine_accounts.redmine_user_id = EXCLUDED.redmine_user_id
				THEN redmine_accounts.poll_cursor ELSE EXCLUDED.poll_cursor END,
			due_checked_on = CASE
				WHEN redmine_accounts.state = 'active' AND redmine_accounts.redmine_user_id = EXCLUDED.redmine_user_id
				THEN redmine_accounts.due_checked_on ELSE NULL END,
			redmine_user_id = EXCLUDED.redmine_user_id,
			redmine_name    = EXCLUDED.redmine_name,
			api_key         = EXCLUDED.api_key,
			state           = 'active',
			verified_at     = EXCLUDED.verified_at,
			linked_at       = EXCLUDED.linked_at,
			expires_at      = EXCLUDED.expires_at`

	_, err := r.db.ExecContext(ctx, query, account.UserID, account.RedmineUserID, account.RedmineName,
		account.SealedKey, account.PollCursor, account.VerifiedAt, account.LinkedAt, account.ExpiresAt)
	if err != nil {
		op.Failed(err).Str("user_id", account.UserID).Msg("failed to save redmine account")
		return fmt.Errorf("failed to save redmine account: %w", err)
	}

	op.Debug().Str("user_id", account.UserID).Msg("redmine account saved")

	return nil
}

// Get возвращает непротухшую привязку.
func (r *AccountRepository) Get(ctx context.Context, userID string) (*domain.Account, error) {
	op := logger.NewLogOp(ctx, log, "Get")

	query := `SELECT ` + accountColumns + ` FROM redmine_accounts WHERE user_id = $1 AND expires_at > $2`

	var row accountRow
	if err := r.db.GetContext(ctx, &row, query, userID, time.Now()); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrNotLinked
		}
		op.Failed(err).Str("user_id", userID).Msg("failed to get redmine account")
		return nil, fmt.Errorf("failed to get redmine account: %w", err)
	}

	return row.toDomain(), nil
}

// Delete удаляет привязку вместе с её очередью уведомлений.
func (r *AccountRepository) Delete(ctx context.Context, userID string) error {
	op := logger.NewLogOp(ctx, log, "Delete")

	if _, err := r.db.ExecContext(ctx, `DELETE FROM redmine_accounts WHERE user_id = $1`, userID); err != nil {
		op.Failed(err).Str("user_id", userID).Msg("failed to delete redmine account")
		return fmt.Errorf("failed to delete redmine account: %w", err)
	}

	op.Debug().Str("user_id", userID).Msg("redmine account deleted")

	return nil
}

// MarkInvalid выключает привязку, если в базе всё тот же ключ.
func (r *AccountRepository) MarkInvalid(ctx context.Context, userID string, sealedKey []byte) error {
	op := logger.NewLogOp(ctx, log, "MarkInvalid")

	_, err := r.db.ExecContext(ctx,
		`UPDATE redmine_accounts SET state = 'invalid' WHERE user_id = $1 AND api_key = $2`, userID, sealedKey)
	if err != nil {
		op.Failed(err).Str("user_id", userID).Msg("failed to invalidate redmine account")
		return fmt.Errorf("failed to invalidate redmine account: %w", err)
	}

	return nil
}

// Touch отмечает проверку ключа и продлевает срок активной привязки.
func (r *AccountRepository) Touch(ctx context.Context, userID string, verifiedAt, expiresAt time.Time) error {
	op := logger.NewLogOp(ctx, log, "Touch")

	_, err := r.db.ExecContext(ctx, `
		UPDATE redmine_accounts
		SET verified_at = GREATEST(verified_at, $2), expires_at = GREATEST(expires_at, $3)
		WHERE user_id = $1 AND state = 'active'`, userID, verifiedAt, expiresAt)
	if err != nil {
		op.Failed(err).Str("user_id", userID).Msg("failed to touch redmine account")
		return fmt.Errorf("failed to touch redmine account: %w", err)
	}

	return nil
}

// Pollable возвращает активные привязки этих пользователей для опроса изменений.
func (r *AccountRepository) Pollable(ctx context.Context, userIDs []string) ([]domain.Account, error) {
	if len(userIDs) == 0 {
		return nil, nil
	}

	op := logger.NewLogOp(ctx, log, "Pollable")

	var rows []accountRow
	err := r.db.SelectContext(ctx, &rows, `SELECT `+accountColumns+` FROM redmine_accounts
		WHERE state = 'active' AND expires_at > $1 AND user_id = ANY($2)
		ORDER BY user_id`, time.Now(), userIDs)
	if err != nil {
		op.Failed(err).Int("users", len(userIDs)).Msg("failed to list pollable redmine accounts")
		return nil, fmt.Errorf("failed to list pollable redmine accounts: %w", err)
	}

	accounts := make([]domain.Account, 0, len(rows))
	for i := range rows {
		accounts = append(accounts, *rows[i].toDomain())
	}

	return accounts, nil
}

// AdvanceCursor сдвигает курсор опроса только вперёд: опрос, закончившийся
// позже соседнего, не откатывает его.
func (r *AccountRepository) AdvanceCursor(ctx context.Context, userID string, cursor time.Time) error {
	op := logger.NewLogOp(ctx, log, "AdvanceCursor")

	_, err := r.db.ExecContext(ctx,
		`UPDATE redmine_accounts SET poll_cursor = GREATEST(poll_cursor, $2) WHERE user_id = $1`, userID, cursor)
	if err != nil {
		op.Failed(err).Str("user_id", userID).Msg("failed to advance redmine poll cursor")
		return fmt.Errorf("failed to advance redmine poll cursor: %w", err)
	}

	return nil
}

// MarkDueChecked отмечает день, за который собраны напоминания о сроке.
func (r *AccountRepository) MarkDueChecked(ctx context.Context, userID, day string) error {
	op := logger.NewLogOp(ctx, log, "MarkDueChecked")

	_, err := r.db.ExecContext(ctx, `UPDATE redmine_accounts SET due_checked_on = $2::date
		WHERE user_id = $1 AND due_checked_on IS DISTINCT FROM $2::date`, userID, day)
	if err != nil {
		op.Failed(err).Str("user_id", userID).Msg("failed to mark redmine due check")
		return fmt.Errorf("failed to mark redmine due check: %w", err)
	}

	return nil
}

// DeleteExpired удаляет протухшие привязки: пользователь давно не заходил, ключ
// хранить незачем.
func (r *AccountRepository) DeleteExpired(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM redmine_accounts WHERE expires_at <= $1`, time.Now())
	if err != nil {
		logger.NewLogOp(ctx, log, "DeleteExpired").Failed(err).Msg("failed to delete expired redmine accounts")
		return 0, fmt.Errorf("failed to delete expired redmine accounts: %w", err)
	}

	deleted, _ := res.RowsAffected()

	return deleted, nil
}
