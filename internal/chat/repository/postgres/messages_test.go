package postgres

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// newGroupChat заводит чат группы со студентом a и возвращает его id.
func newGroupChat(t *testing.T) (*MessageRepository, *sqlx.DB, uuid.UUID) {
	t.Helper()

	chats, db := newChatRepo(t)
	if _, err := chats.SyncMembers(context.Background(), memberSync("a", time.Now(),
		spec(domain.KindGroup, "group:ИТ25-11"))); err != nil {
		t.Fatalf("SyncMembers() returned error: %v", err)
	}

	var chatID uuid.UUID
	if err := db.Get(&chatID, `SELECT id FROM chats`); err != nil {
		t.Fatalf("find chat: %v", err)
	}

	return NewMessageRepository(db), db, chatID
}

// message собирает сообщение студента a с новым client_id.
func message(chatID uuid.UUID, content string) *domain.Message {
	return &domain.Message{
		ChatID:     chatID,
		ClientID:   uuid.New(),
		SenderID:   "a",
		SenderName: "Студент a",
		Content:    content,
		CreatedAt:  time.Now().UTC(),
	}
}

// TestCreateNumbersMessages - номера идут по чату с единицы, отправитель
// прочитал своё, повтор с тем же client_id отдаёт то же сообщение.
func TestCreateNumbersMessages(t *testing.T) {
	repo, db, chatID := newGroupChat(t)
	ctx := context.Background()

	first := message(chatID, "первое")
	for i, msg := range []*domain.Message{first, message(chatID, "второе")} {
		created, isNew, err := repo.Create(ctx, msg, nil)
		if err != nil {
			t.Fatalf("Create() returned error: %v", err)
		}
		if !isNew || created.Seq != int64(i+1) {
			t.Fatalf("Create() = seq %d new %v, want seq %d new", created.Seq, isNew, i+1)
		}
	}

	repeat, isNew, err := repo.Create(ctx, first, nil)
	if err != nil {
		t.Fatalf("repeated Create() returned error: %v", err)
	}
	if isNew || repeat.Seq != 1 || repeat.Content != "первое" {
		t.Errorf("repeated Create() = %+v new %v, want seq 1 not new", repeat, isNew)
	}

	var lastSeq, lastRead int64
	if err := db.Get(&lastSeq, `SELECT last_seq FROM chats WHERE id = $1`, chatID); err != nil {
		t.Fatalf("read last_seq: %v", err)
	}
	if err := db.Get(&lastRead, `SELECT last_read_seq FROM chat_members WHERE chat_id = $1 AND user_id = 'a'`, chatID); err != nil {
		t.Fatalf("read last_read_seq: %v", err)
	}
	if lastSeq != 2 || lastRead != 2 {
		t.Errorf("last_seq = %d, last_read_seq = %d, want 2 and 2", lastSeq, lastRead)
	}
}

// TestCreateConcurrent - параллельные отправки получают номера без дыр и
// повторов, параллельные повторы одного client_id дают одно сообщение.
func TestCreateConcurrent(t *testing.T) {
	repo, db, chatID := newGroupChat(t)
	ctx := context.Background()
	retried := message(chatID, "повтор")

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		seqs []int64
	)
	errs := make(chan error, 40)
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			msg := message(chatID, "параллельное")
			if i%2 == 0 {
				msg = retried
			}
			created, isNew, err := repo.Create(ctx, msg, nil)
			if err != nil {
				errs <- err
				return
			}
			if isNew {
				mu.Lock()
				seqs = append(seqs, created.Seq)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("Create() returned error: %v", err)
	}

	slices.Sort(seqs)
	if len(seqs) != 21 || seqs[0] != 1 || seqs[20] != 21 {
		t.Fatalf("new seqs = %v, want 1..21", seqs)
	}

	var stored int
	if err := db.Get(&stored, `SELECT count(*) FROM chat_messages WHERE client_id = $1`, retried.ClientID); err != nil {
		t.Fatalf("count retried: %v", err)
	}
	if stored != 1 {
		t.Errorf("retried message stored %d times, want 1", stored)
	}
}

// TestListPages - последняя страница, история вверх и догрузка вниз отдают
// сообщения по возрастанию и честно говорят, есть ли ещё.
func TestListPages(t *testing.T) {
	repo, _, chatID := newGroupChat(t)
	ctx := context.Background()

	for range 7 {
		if _, _, err := repo.Create(ctx, message(chatID, "текст"), nil); err != nil {
			t.Fatalf("Create() returned error: %v", err)
		}
	}

	for _, tc := range []struct {
		name    string
		query   domain.MessageQuery
		want    []int64
		hasMore bool
	}{
		{"последняя страница", domain.MessageQuery{Limit: 3}, []int64{5, 6, 7}, true},
		{"старее 5", domain.MessageQuery{BeforeSeq: 5, Limit: 3}, []int64{2, 3, 4}, true},
		{"старее 2", domain.MessageQuery{BeforeSeq: 2, Limit: 3}, []int64{1}, false},
		{"новее 4", domain.MessageQuery{AfterSeq: seqRef(4), Limit: 2}, []int64{5, 6}, true},
		{"новее 5", domain.MessageQuery{AfterSeq: seqRef(5), Limit: 10}, []int64{6, 7}, false},
		{"с начала", domain.MessageQuery{AfterSeq: seqRef(0), Limit: 2}, []int64{1, 2}, true},
	} {
		page, err := repo.List(ctx, chatID, tc.query)
		if err != nil {
			t.Fatalf("%s: List() returned error: %v", tc.name, err)
		}

		got := make([]int64, 0, len(page.Messages))
		for _, msg := range page.Messages {
			got = append(got, msg.Seq)
		}
		if !slices.Equal(got, tc.want) || page.HasMore != tc.hasMore {
			t.Errorf("%s: List() = %v has_more %v, want %v has_more %v", tc.name, got, page.HasMore, tc.want, tc.hasMore)
		}
	}
}

// TestMarkDeleted - удаление идемпотентно, удалённое остаётся в истории без
// текста, несуществующий номер - ErrMessageNotFound.
func TestMarkDeleted(t *testing.T) {
	repo, _, chatID := newGroupChat(t)
	ctx := context.Background()

	for _, content := range []string{"оставить", "удалить"} {
		if _, _, err := repo.Create(ctx, message(chatID, content), nil); err != nil {
			t.Fatalf("Create() returned error: %v", err)
		}
	}

	for i, want := range []bool{true, false} {
		deleted, err := repo.MarkDeleted(ctx, chatID, 2, "admin1", time.Now())
		if err != nil {
			t.Fatalf("MarkDeleted() #%d returned error: %v", i+1, err)
		}
		if deleted != want {
			t.Errorf("MarkDeleted() #%d = %v, want %v", i+1, deleted, want)
		}
	}
	if _, err := repo.MarkDeleted(ctx, chatID, 99, "admin1", time.Now()); !errors.Is(err, domain.ErrMessageNotFound) {
		t.Errorf("MarkDeleted(99) error = %v, want ErrMessageNotFound", err)
	}

	page, err := repo.List(ctx, chatID, domain.MessageQuery{Limit: 10})
	if err != nil {
		t.Fatalf("List() returned error: %v", err)
	}
	if len(page.Messages) != 2 {
		t.Fatalf("List() returned %d messages, want 2", len(page.Messages))
	}
	if gone := page.Messages[1]; !gone.Deleted() || gone.Content != "" {
		t.Errorf("deleted message = %+v, want tombstone without text", gone)
	}
	if kept := page.Messages[0]; kept.Deleted() || kept.Content != "оставить" {
		t.Errorf("kept message = %+v", kept)
	}
}

// seqRef - граница after_seq для запроса.
func seqRef(seq int64) *int64 {
	return &seq
}
