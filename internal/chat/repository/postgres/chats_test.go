package postgres

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/platform/pgtest"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// chatTables - все таблицы чатов: связаны внешними ключами, чистятся вместе.
var chatTables = []string{"chat_attachments", "chat_messages", "chat_member_syncs", "chat_members", "chats"}

// newChatRepo поднимает хранилище чатов на чистых таблицах.
func newChatRepo(t *testing.T) (*ChatRepository, *sqlx.DB) {
	t.Helper()

	db := pgtest.DB(t, chatTables...)
	return NewChatRepository(db), db
}

// spec собирает стандартный чат с ключом и политикой участников.
func spec(kind, key string) domain.ChatSpec {
	return domain.ChatSpec{Kind: kind, ScopeKey: key, Title: key, WritePolicy: domain.WriteMembers}
}

// memberSync собирает снимок студента на заданный момент.
func memberSync(userID string, groupsAt time.Time, specs ...domain.ChatSpec) *domain.MemberSync {
	hash := ""
	for _, s := range specs {
		hash += s.ScopeKey + ";"
	}

	return &domain.MemberSync{
		UserID:    userID,
		UserName:  "Студент " + userID,
		UserRole:  "student",
		GroupsAt:  groupsAt,
		ScopeHash: hash,
		Specs:     specs,
		SyncedAt:  time.Now().UTC(),
	}
}

// memberChats возвращает ключи чатов, в которых состоит пользователь.
func memberChats(t *testing.T, repo *ChatRepository, userID string) []string {
	t.Helper()

	summaries, err := repo.ListByMember(context.Background(), userID)
	if err != nil {
		t.Fatalf("ListByMember() returned error: %v", err)
	}

	keys := make([]string, 0, len(summaries))
	for _, s := range summaries {
		keys = append(keys, s.ScopeKey)
	}
	return keys
}

// TestSyncMembersJoinsChats - первый снимок заводит чаты и вводит в них, второй
// студент той же группы попадает в тот же чат, а не в новый.
func TestSyncMembersJoinsChats(t *testing.T) {
	repo, db := newChatRepo(t)
	ctx := context.Background()
	at := time.Now().Add(-time.Hour)

	res, err := repo.SyncMembers(ctx, memberSync("a", at, spec(domain.KindCourse, "course:ИТ25"), spec(domain.KindGroup, "group:ИТ25-11")))
	if err != nil {
		t.Fatalf("SyncMembers() returned error: %v", err)
	}
	if !res.Applied || !res.Changed {
		t.Fatalf("SyncMembers() = %+v, want applied and changed", res)
	}
	if _, err := repo.SyncMembers(ctx, memberSync("b", at, spec(domain.KindGroup, "group:ИТ25-11"))); err != nil {
		t.Fatalf("SyncMembers() returned error: %v", err)
	}

	var chats int
	if err := db.Get(&chats, `SELECT count(*) FROM chats`); err != nil {
		t.Fatalf("count chats: %v", err)
	}
	if chats != 2 {
		t.Errorf("chats = %d, want 2", chats)
	}
	if got := memberChats(t, repo, "a"); len(got) != 2 {
		t.Errorf("member chats of a = %v, want 2", got)
	}
	if got := memberChats(t, repo, "b"); len(got) != 1 || got[0] != "group:ИТ25-11" {
		t.Errorf("member chats of b = %v, want [group:ИТ25-11]", got)
	}
}

// TestSyncMembersSkipsOlderSnapshot - снимок старее применённого и тот же
// снимок повторно ничего не меняют.
func TestSyncMembersSkipsOlderSnapshot(t *testing.T) {
	repo, _ := newChatRepo(t)
	ctx := context.Background()
	now := time.Now()

	if _, err := repo.SyncMembers(ctx, memberSync("a", now, spec(domain.KindEnglish, "english:2026:ИТ25:B2.05"))); err != nil {
		t.Fatalf("SyncMembers() returned error: %v", err)
	}

	for name, sync := range map[string]*domain.MemberSync{
		"старый снимок": memberSync("a", now.Add(-24*time.Hour), spec(domain.KindEnglish, "english:2025:ИТ25:B1.21")),
		"тот же снимок": memberSync("a", now, spec(domain.KindEnglish, "english:2026:ИТ25:B2.05")),
		"без времени":   memberSync("a", time.Time{}, spec(domain.KindGroup, "group:ИТ25-11")),
	} {
		res, err := repo.SyncMembers(ctx, sync)
		if err != nil {
			t.Fatalf("%s: SyncMembers() returned error: %v", name, err)
		}
		if res.Applied {
			t.Errorf("%s: SyncMembers() applied, want skipped", name)
		}
	}

	if got := memberChats(t, repo, "a"); len(got) != 1 || got[0] != "english:2026:ИТ25:B2.05" {
		t.Errorf("member chats = %v, want [english:2026:ИТ25:B2.05]", got)
	}
}

// TestSyncMembersLeavesStaleChats - новый снимок выводит из чатов, которые ему
// не полагаются, а чужие виды чатов не трогает.
func TestSyncMembersLeavesStaleChats(t *testing.T) {
	repo, db := newChatRepo(t)
	ctx := context.Background()
	now := time.Now()

	if _, err := repo.SyncMembers(ctx, memberSync("a", now.Add(-time.Hour),
		spec(domain.KindGroup, "group:ИТ25-11"), spec(domain.KindProfile, "profile:ИТ25:BE"))); err != nil {
		t.Fatalf("SyncMembers() returned error: %v", err)
	}

	// Ручной чат вне синхронизации: из него новый снимок не выводит
	manual := uuid.New()
	db.MustExec(`INSERT INTO chats (id, kind, scope_key, title, write_policy, created_at)
		VALUES ($1, 'manual', 'manual:1', 'Команда', 'members', now())`, manual)
	db.MustExec(`INSERT INTO chat_members (chat_id, user_id, user_name, user_role, joined_at)
		VALUES ($1, 'a', 'Студент a', 'student', now())`, manual)

	res, err := repo.SyncMembers(ctx, memberSync("a", now, spec(domain.KindGroup, "group:ИТ25-11")))
	if err != nil {
		t.Fatalf("SyncMembers() returned error: %v", err)
	}
	if !res.Applied || !res.Changed {
		t.Fatalf("SyncMembers() = %+v, want applied and changed", res)
	}

	got := memberChats(t, repo, "a")
	if len(got) != 2 {
		t.Fatalf("member chats = %v, want group and manual", got)
	}
	for _, key := range got {
		if key == "profile:ИТ25:BE" {
			t.Errorf("member still in stale chat: %v", got)
		}
	}
}

// TestSyncMembersNewcomerHasNoUnread - вступивший получает отметку прочтения на
// последнем сообщении: история чата не считается непрочитанной.
func TestSyncMembersNewcomerHasNoUnread(t *testing.T) {
	repo, db := newChatRepo(t)
	ctx := context.Background()
	group := spec(domain.KindGroup, "group:ИТ25-11")

	if _, err := repo.SyncMembers(ctx, memberSync("a", time.Now(), group)); err != nil {
		t.Fatalf("SyncMembers() returned error: %v", err)
	}
	db.MustExec(`UPDATE chats SET last_seq = 7`)

	if _, err := repo.SyncMembers(ctx, memberSync("b", time.Now(), group)); err != nil {
		t.Fatalf("SyncMembers() returned error: %v", err)
	}

	summaries, err := repo.ListByMember(ctx, "b")
	if err != nil {
		t.Fatalf("ListByMember() returned error: %v", err)
	}
	if len(summaries) != 1 || summaries[0].LastReadSeq != 7 {
		t.Errorf("newcomer summary = %+v, want last_read_seq 7", summaries)
	}
}

// TestSyncMembersConcurrentDevices - два устройства одного студента с разными
// снимками синхронизируются наперегонки: без дедлоков, побеждает свежий снимок.
func TestSyncMembersConcurrentDevices(t *testing.T) {
	repo, _ := newChatRepo(t)
	ctx := context.Background()
	now := time.Now()

	older := memberSync("a", now.Add(-24*time.Hour), spec(domain.KindEnglish, "english:2025:ИТ25:B1.21"), spec(domain.KindGroup, "group:ИТ25-11"))
	newer := memberSync("a", now, spec(domain.KindEnglish, "english:2026:ИТ25:B2.05"), spec(domain.KindGroup, "group:ИТ25-11"))

	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			snapshot := older
			if i%2 == 0 {
				snapshot = newer
			}
			if _, err := repo.SyncMembers(ctx, snapshot); err != nil {
				errs <- fmt.Errorf("sync %d: %w", i, err)
			}
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Error(err)
	}

	got := memberChats(t, repo, "a")
	if len(got) != 2 {
		t.Fatalf("member chats = %v, want newer snapshot", got)
	}
	for _, key := range got {
		if key == "english:2025:ИТ25:B1.21" {
			t.Errorf("older snapshot won: %v", got)
		}
	}
}

// TestListLastMessage - в списке последнее неудалённое сообщение, удалённые не
// в непрочитанных, чаты с активностью выше пустых, админ видит все чаты.
func TestListLastMessage(t *testing.T) {
	repo, db := newChatRepo(t)
	ctx := context.Background()

	if _, err := repo.SyncMembers(ctx, memberSync("a", time.Now(),
		spec(domain.KindCourse, "course:ИТ25"), spec(domain.KindGroup, "group:ИТ25-11"))); err != nil {
		t.Fatalf("SyncMembers() returned error: %v", err)
	}

	var groupID uuid.UUID
	if err := db.Get(&groupID, `SELECT id FROM chats WHERE scope_key = 'group:ИТ25-11'`); err != nil {
		t.Fatalf("find group chat: %v", err)
	}
	db.MustExec(`INSERT INTO chat_messages (chat_id, seq, client_id, sender_id, sender_name, content, created_at, deleted_at)
		VALUES ($1, 1, $2, 'a', 'Студент a', 'первое', now(), NULL),
		       ($1, 2, $3, 'a', 'Студент a', 'удалённое', now(), now())`, groupID, uuid.New(), uuid.New())
	db.MustExec(`UPDATE chats SET last_seq = 2, last_message_at = now() WHERE id = $1`, groupID)

	summaries, err := repo.ListByMember(ctx, "a")
	if err != nil {
		t.Fatalf("ListByMember() returned error: %v", err)
	}
	if len(summaries) != 2 || summaries[0].ScopeKey != "group:ИТ25-11" {
		t.Fatalf("ListByMember() order = %+v, want group chat first", summaries)
	}
	if last := summaries[0].LastMessage; last == nil || last.Seq != 1 || last.Content != "первое" {
		t.Errorf("last message = %+v, want seq 1", last)
	}
	if summaries[0].UnreadCount != 1 {
		t.Errorf("unread = %d, want 1: the deleted message does not count", summaries[0].UnreadCount)
	}
	if summaries[1].LastMessage != nil {
		t.Errorf("empty chat has last message: %+v", summaries[1].LastMessage)
	}

	all, err := repo.ListAll(ctx)
	if err != nil {
		t.Fatalf("ListAll() returned error: %v", err)
	}
	if len(all) != 2 || all[0].LastReadSeq != all[0].LastSeq || all[0].UnreadCount != 0 {
		t.Errorf("ListAll() = %+v, want 2 chats read up to last_seq", all)
	}
}

// TestMarkReadOnlyGrows - отметка прочтения только растёт и не уходит за
// последнее сообщение, у не участника не появляется.
func TestMarkReadOnlyGrows(t *testing.T) {
	repo, db := newChatRepo(t)
	ctx := context.Background()

	if _, err := repo.SyncMembers(ctx, memberSync("a", time.Now(), spec(domain.KindGroup, "group:ИТ25-11"))); err != nil {
		t.Fatalf("SyncMembers() returned error: %v", err)
	}
	var chatID uuid.UUID
	if err := db.Get(&chatID, `SELECT id FROM chats`); err != nil {
		t.Fatalf("find chat: %v", err)
	}
	db.MustExec(`UPDATE chats SET last_seq = 5`)

	for _, tc := range []struct {
		user  string
		seq   int64
		read  int64
		moved bool
	}{
		{"a", 3, 3, true},
		{"a", 2, 0, false},
		{"a", 10, 5, true},
		{"a", 5, 0, false},
		{"stranger", 4, 0, false},
	} {
		read, moved, err := repo.MarkRead(ctx, chatID, tc.user, tc.seq)
		if err != nil {
			t.Fatalf("MarkRead(%s, %d) returned error: %v", tc.user, tc.seq, err)
		}
		if read != tc.read || moved != tc.moved {
			t.Errorf("MarkRead(%s, %d) = %d %v, want %d %v", tc.user, tc.seq, read, moved, tc.read, tc.moved)
		}
	}

	members, err := repo.Members(ctx, chatID)
	if err != nil || len(members) != 1 || members[0].UserID != "a" || members[0].UserName != "Студент a" {
		t.Errorf("Members() = %+v, %v", members, err)
	}
}
