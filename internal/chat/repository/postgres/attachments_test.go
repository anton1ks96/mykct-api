package postgres

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/google/uuid"
)

// newAttachment собирает незагруженное вложение загрузчика в чате.
func newAttachment(chatID uuid.UUID, uploader string, size int64, at time.Time) *domain.Attachment {
	id := uuid.New()
	return &domain.Attachment{
		ID:         id,
		ChatID:     chatID,
		UploaderID: uploader,
		Kind:       domain.AttachmentImage,
		MIME:       "image/jpeg",
		Name:       "photo.jpg",
		Size:       size,
		Width:      1280,
		Thumb:      []byte{0xff, 0xd8},
		StorageKey: "upload/" + chatID.String() + "/" + id.String(),
		Status:     domain.AttachmentPending,
		CreatedAt:  at,
		ExpiresAt:  at.Add(time.Hour),
	}
}

// TestReserveQuotaWindows - сутки и неделя считаются по своим окнам, без
// квоты загрузка не ограничена.
func TestReserveQuotaWindows(t *testing.T) {
	_, db, chatID := newGroupChat(t)
	repo := NewAttachmentRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()
	quota := domain.Quota{DayBytes: 100, WeekBytes: 150}

	// Отправлено три дня назад: в неделе считается, в сутках нет
	old := now.Add(-72 * time.Hour)
	sent := newAttachment(chatID, "a", 80, old)
	if err := repo.Reserve(ctx, sent, quota, old); err != nil {
		t.Fatalf("Reserve() old returned error: %v", err)
	}
	db.MustExec(`INSERT INTO chat_messages (chat_id, seq, client_id, sender_id, sender_name, content, created_at)
		VALUES ($1, 1, $2, 'a', 'Студент a', '', $3)`, chatID, uuid.New(), old)
	db.MustExec(`UPDATE chat_attachments SET status = 'ready', message_seq = 1, position = 1, expires_at = NULL
		WHERE id = $1`, sent.ID)
	if err := repo.Reserve(ctx, newAttachment(chatID, "a", 60, now), quota, now); err != nil {
		t.Fatalf("Reserve() returned error: %v", err)
	}

	var quotaErr *domain.QuotaError
	err := repo.Reserve(ctx, newAttachment(chatID, "a", 50, now), quota, now)
	if !errors.As(err, &quotaErr) || quotaErr.Window != domain.QuotaDay || quotaErr.Used != 60 {
		t.Fatalf("Reserve() over day = %v, want day quota error with 60 used", err)
	}
	err = repo.Reserve(ctx, newAttachment(chatID, "a", 20, now), quota, now)
	if !errors.As(err, &quotaErr) || quotaErr.Window != domain.QuotaWeek || quotaErr.Used != 140 {
		t.Fatalf("Reserve() over week = %v, want week quota error with 140 used", err)
	}
	if !errors.Is(err, domain.ErrQuotaExceeded) {
		t.Errorf("quota error does not match ErrQuotaExceeded")
	}

	// Чужая квота не мешает, без квоты - сколько угодно
	if err := repo.Reserve(ctx, newAttachment(chatID, "b", 90, now), quota, now); err != nil {
		t.Errorf("Reserve() for another user returned error: %v", err)
	}
	if err := repo.Reserve(ctx, newAttachment(chatID, "a", 1000, now), domain.Quota{}, now); err != nil {
		t.Errorf("Reserve() without quota returned error: %v", err)
	}
}

// TestReserveConcurrent - параллельные заявки не обходят квоту: замок на
// пользователя пропускает ровно столько, сколько влезает.
func TestReserveConcurrent(t *testing.T) {
	_, db, chatID := newGroupChat(t)
	repo := NewAttachmentRepository(db)
	now := time.Now().UTC()

	var (
		wg       sync.WaitGroup
		accepted atomic.Int32
	)
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := repo.Reserve(context.Background(), newAttachment(chatID, "a", 30, now),
				domain.Quota{DayBytes: 100, WeekBytes: 100}, now)
			switch {
			case err == nil:
				accepted.Add(1)
			case !errors.Is(err, domain.ErrQuotaExceeded):
				t.Errorf("Reserve() returned error: %v", err)
			}
		}()
	}
	wg.Wait()

	if got := accepted.Load(); got != 3 {
		t.Errorf("accepted %d reservations of 30 bytes in 100, want 3", got)
	}
}

// TestCreateBindsReadyAttachments - прикрепляются только готовые свои
// вложения этого чата; неудача откатывает сообщение вместе с номером.
func TestCreateBindsReadyAttachments(t *testing.T) {
	messages, db, chatID := newGroupChat(t)
	repo := NewAttachmentRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	first := newAttachment(chatID, "a", 10, now)
	second := newAttachment(chatID, "a", 20, now)
	foreign := newAttachment(chatID, "b", 30, now)
	for _, att := range []*domain.Attachment{first, second, foreign} {
		if err := repo.Reserve(ctx, att, domain.Quota{}, now); err != nil {
			t.Fatalf("Reserve() returned error: %v", err)
		}
	}

	// Ещё не загружено - сообщения нет, номер не сдвинулся
	if _, _, err := messages.Create(ctx, message(chatID, "фото"), []uuid.UUID{first.ID}); !errors.Is(err, domain.ErrAttachmentNotUploaded) {
		t.Fatalf("Create() with pending attachment error = %v, want ErrAttachmentNotUploaded", err)
	}
	var lastSeq int64
	if err := db.Get(&lastSeq, `SELECT last_seq FROM chats WHERE id = $1`, chatID); err != nil || lastSeq != 0 {
		t.Fatalf("last_seq after rollback = %d (%v), want 0", lastSeq, err)
	}

	for _, att := range []*domain.Attachment{first, second, foreign} {
		if err := repo.MarkReady(ctx, att.ID, "chat/"+att.ID.String()); err != nil {
			t.Fatalf("MarkReady() returned error: %v", err)
		}
	}

	if _, _, err := messages.Create(ctx, message(chatID, "чужое"), []uuid.UUID{foreign.ID}); !errors.Is(err, domain.ErrAttachmentNotUploaded) {
		t.Fatalf("Create() with foreign attachment error = %v, want ErrAttachmentNotUploaded", err)
	}

	created, _, err := messages.Create(ctx, message(chatID, "фото"), []uuid.UUID{second.ID, first.ID})
	if err != nil {
		t.Fatalf("Create() returned error: %v", err)
	}
	if _, _, err := messages.Create(ctx, message(chatID, "повтор"), []uuid.UUID{first.ID}); !errors.Is(err, domain.ErrAttachmentNotUploaded) {
		t.Fatalf("Create() with sent attachment error = %v, want ErrAttachmentNotUploaded", err)
	}

	bound, err := repo.ByMessages(ctx, []domain.MessageKey{{ChatID: chatID, Seq: created.Seq}})
	if err != nil {
		t.Fatalf("ByMessages() returned error: %v", err)
	}
	if len(bound) != 2 || bound[0].ID != second.ID || bound[1].ID != first.ID || !bound[0].ExpiresAt.IsZero() {
		t.Errorf("bound attachments = %+v, want second then first without expiry", bound)
	}
	if bound[0].Width != 1280 || len(bound[0].Thumb) != 2 {
		t.Errorf("attachment lost layout data: %+v", bound[0])
	}
}

// TestFindUnboundAndDeleteExpired - выборка видит только свои неотправленные
// живые вложения, чистка удаляет только брошенные и отдаёт их ключи.
func TestFindUnboundAndDeleteExpired(t *testing.T) {
	_, db, chatID := newGroupChat(t)
	repo := NewAttachmentRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	live := newAttachment(chatID, "a", 10, now)
	stale := newAttachment(chatID, "a", 10, now.Add(-2*time.Hour))
	foreign := newAttachment(chatID, "b", 10, now)
	for _, att := range []*domain.Attachment{live, stale, foreign} {
		if err := repo.Reserve(ctx, att, domain.Quota{}, now); err != nil {
			t.Fatalf("Reserve() returned error: %v", err)
		}
	}

	found, err := repo.FindUnbound(ctx, chatID, "a", []uuid.UUID{live.ID, stale.ID, foreign.ID}, now)
	if err != nil {
		t.Fatalf("FindUnbound() returned error: %v", err)
	}
	if len(found) != 1 || found[0].ID != live.ID {
		t.Errorf("FindUnbound() = %+v, want only the live own attachment", found)
	}

	expired, err := repo.ListExpired(ctx, now, 10)
	if err != nil || len(expired) != 1 || expired[0].ID != stale.ID {
		t.Fatalf("ListExpired() = %+v, %v; want only the stale one", expired, err)
	}

	// Удаляются только всё ещё брошенные: живое из списка не трогается
	deleted, err := repo.DeleteExpired(ctx, []uuid.UUID{stale.ID, live.ID}, now)
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteExpired() = %d, %v; want 1", deleted, err)
	}
	if left, _ := repo.ListExpired(ctx, now.Add(2*time.Hour), 10); len(left) != 2 {
		t.Errorf("after cleanup expired later = %+v, want live and foreign", left)
	}

	var notUploaded *domain.NotUploadedError
	if err := repo.MarkReady(ctx, stale.ID, "chat/x"); !errors.As(err, &notUploaded) || notUploaded.IDs[0] != stale.ID {
		t.Errorf("MarkReady() of a deleted row = %v, want NotUploadedError", err)
	}
}

// TestReserveIgnoresExpired - брошенная заявка перестаёт занимать квоту в свой
// срок, ещё до чистки.
func TestReserveIgnoresExpired(t *testing.T) {
	_, db, chatID := newGroupChat(t)
	repo := NewAttachmentRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()
	quota := domain.Quota{DayBytes: 100, WeekBytes: 100}

	abandoned := now.Add(-2 * time.Hour)
	if err := repo.Reserve(ctx, newAttachment(chatID, "a", 80, abandoned), quota, abandoned); err != nil {
		t.Fatalf("Reserve() abandoned returned error: %v", err)
	}
	if err := repo.Reserve(ctx, newAttachment(chatID, "a", 60, now), quota, now); err != nil {
		t.Errorf("Reserve() after the abandoned one expired = %v, want it to fit", err)
	}
}

// TestSetStorageKey - ключ файла меняется только у своего вложения.
func TestSetStorageKey(t *testing.T) {
	_, db, chatID := newGroupChat(t)
	repo := NewAttachmentRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	moved, other := newAttachment(chatID, "a", 10, now), newAttachment(chatID, "a", 10, now)
	for _, att := range []*domain.Attachment{moved, other} {
		if err := repo.Reserve(ctx, att, domain.Quota{}, now); err != nil {
			t.Fatalf("Reserve() returned error: %v", err)
		}
	}
	if err := repo.SetStorageKey(ctx, moved.ID, "deleted/x"); err != nil {
		t.Fatalf("SetStorageKey() returned error: %v", err)
	}

	found, err := repo.FindUnbound(ctx, chatID, "a", []uuid.UUID{moved.ID, other.ID}, now)
	if err != nil || len(found) != 2 {
		t.Fatalf("FindUnbound() = %+v, %v", found, err)
	}
	for _, att := range found {
		if want := map[uuid.UUID]string{moved.ID: "deleted/x", other.ID: other.StorageKey}[att.ID]; att.StorageKey != want {
			t.Errorf("attachment %s key = %s, want %s", att.ID, att.StorageKey, want)
		}
	}
}
