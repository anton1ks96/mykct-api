package postgres

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/platform/pgtest"
	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
)

// moduleTables - таблицы модуля; очередь ссылается на привязки, чистятся вместе.
var moduleTables = []string{"redmine_accounts", "redmine_notifications"}

// newAccountRepo поднимает репозиторий на чистых таблицах модуля.
func newAccountRepo(t *testing.T) *AccountRepository {
	t.Helper()

	return NewAccountRepository(pgtest.DB(t, moduleTables...))
}

// account собирает привязку пользователя с ключом и курсором.
func account(userID string, redmineID int64, key string, cursor time.Time) *domain.Account {
	now := time.Now().UTC().Truncate(time.Second)
	return &domain.Account{
		UserID:        userID,
		RedmineUserID: redmineID,
		RedmineName:   "Иванов Иван",
		SealedKey:     []byte(key),
		PollCursor:    cursor,
		VerifiedAt:    now,
		LinkedAt:      now,
		ExpiresAt:     now.Add(time.Hour),
	}
}

// TestAccountUpsertGet - новая привязка активна и читается целиком.
func TestAccountUpsertGet(t *testing.T) {
	repo := newAccountRepo(t)
	ctx := context.Background()
	cursor := time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)

	if _, err := repo.Get(ctx, "i25s0001"); !errors.Is(err, domain.ErrNotLinked) {
		t.Fatalf("Get() before link error = %v, want ErrNotLinked", err)
	}

	if err := repo.Upsert(ctx, account("i25s0001", 282, "sealed-1", cursor)); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}

	got, err := repo.Get(ctx, "i25s0001")
	if err != nil {
		t.Fatalf("Get() returned error: %v", err)
	}
	if got.State != domain.AccountActive || got.RedmineUserID != 282 || !bytes.Equal(got.SealedKey, []byte("sealed-1")) ||
		!got.PollCursor.Equal(cursor) || got.DueCheckedOn != "" || got.APIKey != "" {
		t.Errorf("unexpected account %+v", got)
	}
}

// TestAccountRelinkKeepsCursor - повторный вход не сбрасывает курсор активной
// привязки, а привязка после invalid начинает с нового курсора.
func TestAccountRelinkKeepsCursor(t *testing.T) {
	repo := newAccountRepo(t)
	ctx := context.Background()
	old := time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	fresh := old.Add(3 * time.Hour)

	if err := repo.Upsert(ctx, account("i25s0001", 282, "sealed-1", old)); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}
	if err := repo.Upsert(ctx, account("i25s0001", 282, "sealed-2", fresh)); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}
	got, _ := repo.Get(ctx, "i25s0001")
	if !got.PollCursor.Equal(old) || !bytes.Equal(got.SealedKey, []byte("sealed-2")) {
		t.Errorf("relink of an active account: cursor %v key %q", got.PollCursor, got.SealedKey)
	}

	if err := repo.MarkInvalid(ctx, "i25s0001", []byte("sealed-2")); err != nil {
		t.Fatalf("MarkInvalid() returned error: %v", err)
	}
	if err := repo.Upsert(ctx, account("i25s0001", 282, "sealed-3", fresh)); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}
	got, _ = repo.Get(ctx, "i25s0001")
	if got.State != domain.AccountActive || !got.PollCursor.Equal(fresh) {
		t.Errorf("relink after invalid: state %s cursor %v", got.State, got.PollCursor)
	}
}

// TestAccountMarkInvalidChecksKey - 401 по старому ключу не гасит свежую привязку.
func TestAccountMarkInvalidChecksKey(t *testing.T) {
	repo := newAccountRepo(t)
	ctx := context.Background()

	if err := repo.Upsert(ctx, account("i25s0001", 282, "sealed-new", time.Now())); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}
	if err := repo.MarkInvalid(ctx, "i25s0001", []byte("sealed-old")); err != nil {
		t.Fatalf("MarkInvalid() returned error: %v", err)
	}
	if got, _ := repo.Get(ctx, "i25s0001"); got.State != domain.AccountActive {
		t.Errorf("stale key invalidated the fresh link: %s", got.State)
	}

	if err := repo.MarkInvalid(ctx, "i25s0001", []byte("sealed-new")); err != nil {
		t.Fatalf("MarkInvalid() returned error: %v", err)
	}
	if got, _ := repo.Get(ctx, "i25s0001"); got.State != domain.AccountInvalid {
		t.Errorf("state = %s, want invalid", got.State)
	}
}

// TestAccountTouchAndExpiry - проверка ключа продлевает срок, протухшая привязка
// не читается и удаляется чисткой.
func TestAccountTouchAndExpiry(t *testing.T) {
	repo := newAccountRepo(t)
	ctx := context.Background()

	expired := account("i25s0002", 300, "sealed", time.Now())
	expired.ExpiresAt = time.Now().Add(-time.Minute)
	if err := repo.Upsert(ctx, expired); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}
	if _, err := repo.Get(ctx, "i25s0002"); !errors.Is(err, domain.ErrNotLinked) {
		t.Errorf("Get() of an expired link error = %v, want ErrNotLinked", err)
	}

	live := account("i25s0001", 282, "sealed", time.Now())
	if err := repo.Upsert(ctx, live); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}
	later := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
	if err := repo.Touch(ctx, "i25s0001", time.Now(), later); err != nil {
		t.Fatalf("Touch() returned error: %v", err)
	}
	if got, _ := repo.Get(ctx, "i25s0001"); !got.ExpiresAt.Equal(later) {
		t.Errorf("ExpiresAt = %v, want %v", got.ExpiresAt, later)
	}

	deleted, err := repo.DeleteExpired(ctx)
	if err != nil || deleted != 1 {
		t.Errorf("DeleteExpired() = %d, %v, want 1", deleted, err)
	}

	if err := repo.Delete(ctx, "i25s0001"); err != nil {
		t.Fatalf("Delete() returned error: %v", err)
	}
	if err := repo.Delete(ctx, "i25s0001"); err != nil {
		t.Errorf("repeated Delete() returned error: %v", err)
	}
	if _, err := repo.Get(ctx, "i25s0001"); !errors.Is(err, domain.ErrNotLinked) {
		t.Errorf("Get() after Delete error = %v, want ErrNotLinked", err)
	}
}

// TestAccountPollableAndCursor - опрашиваются только активные живые привязки
// указанных пользователей, курсор назад не ходит.
func TestAccountPollableAndCursor(t *testing.T) {
	repo := newAccountRepo(t)
	ctx := context.Background()
	cursor := time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)

	for _, a := range []*domain.Account{
		account("i25s0001", 1, "k1", cursor),
		account("i25s0002", 2, "k2", cursor),
		account("i25s0003", 3, "k3", cursor),
	} {
		if err := repo.Upsert(ctx, a); err != nil {
			t.Fatalf("Upsert() returned error: %v", err)
		}
	}
	if err := repo.MarkInvalid(ctx, "i25s0002", []byte("k2")); err != nil {
		t.Fatalf("MarkInvalid() returned error: %v", err)
	}

	got, err := repo.Pollable(ctx, []string{"i25s0001", "i25s0002", "i25s0009"})
	if err != nil {
		t.Fatalf("Pollable() returned error: %v", err)
	}
	if len(got) != 1 || got[0].UserID != "i25s0001" {
		t.Errorf("Pollable() = %+v, want only i25s0001", got)
	}

	later, earlier := cursor.Add(time.Hour), cursor.Add(-time.Hour)
	for _, c := range []time.Time{later, earlier} {
		if err := repo.AdvanceCursor(ctx, "i25s0001", c); err != nil {
			t.Fatalf("AdvanceCursor() returned error: %v", err)
		}
	}
	if a, _ := repo.Get(ctx, "i25s0001"); !a.PollCursor.Equal(later) {
		t.Errorf("cursor = %v, want %v", a.PollCursor, later)
	}
}

// TestAccountDueChecked - отметка дня напоминаний о сроке читается обратно.
func TestAccountDueChecked(t *testing.T) {
	repo := newAccountRepo(t)
	ctx := context.Background()

	if err := repo.Upsert(ctx, account("i25s0001", 282, "k", time.Now())); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}
	for range 2 {
		if err := repo.MarkDueChecked(ctx, "i25s0001", "2026-11-05"); err != nil {
			t.Fatalf("MarkDueChecked() returned error: %v", err)
		}
	}
	if got, _ := repo.Get(ctx, "i25s0001"); got.DueCheckedOn != "2026-11-05" {
		t.Errorf("DueCheckedOn = %q", got.DueCheckedOn)
	}

	// Повторная привязка того же пользователя Redmine отметку не сбрасывает
	if err := repo.Upsert(ctx, account("i25s0001", 282, "k2", time.Now())); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}
	if got, _ := repo.Get(ctx, "i25s0001"); got.DueCheckedOn != "2026-11-05" {
		t.Errorf("relink reset DueCheckedOn to %q", got.DueCheckedOn)
	}
}
