package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/platform/pgtest"
	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
)

// newNotificationRepos поднимает репозитории очереди и привязок на чистых таблицах.
func newNotificationRepos(t *testing.T) (*NotificationRepository, *AccountRepository) {
	t.Helper()

	db := pgtest.DB(t, moduleTables...)
	return NewNotificationRepository(db), NewAccountRepository(db)
}

// notification собирает событие пользователя.
func notification(userID, key string, occurred, sendAt time.Time) domain.Notification {
	return domain.Notification{
		UserID: userID, Key: key, Kind: domain.EventComment, IssueID: 9962, JournalID: 55958,
		Title: "#9962 Тема", Body: "Петрова Анна: Поправьте", OccurredAt: occurred, SendAt: sendAt,
		ExpiresAt: occurred.Add(48 * time.Hour),
	}
}

// TestNotificationsFlow - ключ не даёт дублей, к отправке - только наступившие и
// свежие, захватить можно один раз, отвязка уносит очередь.
func TestNotificationsFlow(t *testing.T) {
	repo, accounts := newNotificationRepos(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	if err := accounts.Upsert(ctx, account("i25s0001", 282, "k", now)); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}

	items := []domain.Notification{
		notification("i25s0001", "j:1", now.Add(-time.Minute), now.Add(-time.Minute)),
		notification("i25s0001", "c:2", now.Add(-time.Minute), now.Add(time.Hour)),
		notification("i25s0001", "j:3", now.Add(-13*time.Hour), now.Add(-13*time.Hour)),
	}
	added, err := repo.Add(ctx, items)
	if err != nil || added != 3 {
		t.Fatalf("Add() = %d, %v, want 3", added, err)
	}
	if added, err := repo.Add(ctx, items[:1]); err != nil || added != 0 {
		t.Errorf("repeated Add() = %d, %v, want 0", added, err)
	}

	due, err := repo.Due(ctx, now, now.Add(-12*time.Hour), 10)
	if err != nil {
		t.Fatalf("Due() returned error: %v", err)
	}
	if len(due) != 1 || due[0].Key != "j:1" || due[0].JournalID != 55958 || due[0].Body != "Петрова Анна: Поправьте" {
		t.Fatalf("Due() = %+v, want only j:1", due)
	}

	for i, want := range []bool{true, false} {
		claimed, err := repo.Claim(ctx, "i25s0001", "j:1", now)
		if err != nil || claimed != want {
			t.Errorf("Claim() #%d = %v, %v, want %v", i+1, claimed, err, want)
		}
	}
	if due, _ := repo.Due(ctx, now, now.Add(-12*time.Hour), 10); len(due) != 0 {
		t.Errorf("claimed notification is still due: %+v", due)
	}

	if err := accounts.Delete(ctx, "i25s0001"); err != nil {
		t.Fatalf("Delete() returned error: %v", err)
	}
	if due, _ := repo.Due(ctx, now.Add(2*time.Hour), now.Add(-24*time.Hour), 10); len(due) != 0 {
		t.Errorf("unlinked user still has notifications: %+v", due)
	}
}

// TestNotificationsExpire - отжившие события удаляет чистка.
func TestNotificationsExpire(t *testing.T) {
	repo, accounts := newNotificationRepos(t)
	ctx := context.Background()
	old := time.Now().UTC().Add(-72 * time.Hour)

	if err := accounts.Upsert(ctx, account("i25s0001", 282, "k", old)); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}
	if _, err := repo.Add(ctx, []domain.Notification{notification("i25s0001", "j:1", old, old)}); err != nil {
		t.Fatalf("Add() returned error: %v", err)
	}

	deleted, err := repo.DeleteExpired(ctx)
	if err != nil || deleted != 1 {
		t.Errorf("DeleteExpired() = %d, %v, want 1", deleted, err)
	}
}

// TestNotificationsFreshBySendAt - напоминание с задержкой свежо по сроку отправки,
// а не по времени события.
func TestNotificationsFreshBySendAt(t *testing.T) {
	repo, accounts := newNotificationRepos(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	if err := accounts.Upsert(ctx, account("i25s0001", 282, "k", now)); err != nil {
		t.Fatalf("Upsert() returned error: %v", err)
	}
	reminder := notification("i25s0001", "c:7", now.Add(-13*time.Hour), now.Add(-time.Minute))
	if _, err := repo.Add(ctx, []domain.Notification{reminder}); err != nil {
		t.Fatalf("Add() returned error: %v", err)
	}

	due, err := repo.Due(ctx, now, now.Add(-12*time.Hour), 10)
	if err != nil || len(due) != 1 {
		t.Errorf("Due() = %+v, %v, want the delayed reminder", due, err)
	}
}
