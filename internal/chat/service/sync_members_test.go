package service

import (
	"context"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/hub"
	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/google/uuid"
)

// chatsStub считает обращения к синхронизации и отдаёт заданный чат.
type chatsStub struct {
	syncs   int
	last    *domain.MemberSync
	access  *domain.ChatAccess
	members []string
	read    int64                // Отметка прочтения пользователя
	all     []domain.ChatSummary // Все чаты - их видит персонал
}

func (s *chatsStub) SyncMembers(_ context.Context, sync *domain.MemberSync) (domain.SyncResult, error) {
	s.syncs++
	s.last = sync
	return domain.SyncResult{Applied: true}, nil
}

func (s *chatsStub) ListByMember(context.Context, string) ([]domain.ChatSummary, error) {
	return nil, nil
}

func (s *chatsStub) ListAll(context.Context) ([]domain.ChatSummary, error) {
	return s.all, nil
}

func (s *chatsStub) FindAccess(context.Context, uuid.UUID, string) (*domain.ChatAccess, error) {
	if s.access == nil {
		return nil, domain.ErrChatNotFound
	}
	return s.access, nil
}

func (s *chatsStub) MemberIDs(context.Context, uuid.UUID) ([]string, error) {
	return s.members, nil
}

func (s *chatsStub) Members(context.Context, uuid.UUID) ([]domain.Member, error) {
	members := make([]domain.Member, 0, len(s.members))
	for _, id := range s.members {
		members = append(members, domain.Member{UserID: id, UserName: "Студент " + id, UserRole: "student"})
	}
	return members, nil
}

func (s *chatsStub) MarkRead(_ context.Context, _ uuid.UUID, _ string, seq int64) (int64, bool, error) {
	if seq <= s.read {
		return 0, false, nil
	}
	s.read = seq
	return seq, true, nil
}

func (s *chatsStub) Cursors(context.Context, string, bool) ([]domain.ChatCursor, error) {
	if s.access == nil {
		return nil, nil
	}
	return []domain.ChatCursor{{ChatID: s.access.ID, LastSeq: s.access.LastSeq}}, nil
}

// testConfig - настройки чатов для тестов: текст до 10 символов, файл до
// 10 МБ, квота 20 МБ в сутки и 30 МБ в неделю.
var testConfig = config.ChatConfig{
	Enabled:          true,
	MessageMaxLength: 10,
	MaxFileBytes:     10 << 20,
	QuotaDayBytes:    20 << 20,
	QuotaWeekBytes:   30 << 20,
	MediaURLTTL:      time.Hour,
}

// newTestService собирает сервис на заглушках без вложений.
func newTestService(chats *chatsStub, messages *messagesStub) *Service {
	return NewService(chats, messages, &attachmentsStub{}, &storageStub{}, hub.New(8, 5), nil, testConfig)
}

// TestSyncMembersCachesSnapshot - тот же снимок второй раз в базу не идёт, а
// изменившийся идёт.
func TestSyncMembersCachesSnapshot(t *testing.T) {
	repo := &chatsStub{}
	svc := newTestService(repo, &messagesStub{})
	ctx := context.Background()

	v := student()
	for range 3 {
		if err := svc.syncMembers(ctx, v); err != nil {
			t.Fatalf("syncMembers() returned error: %v", err)
		}
	}
	if repo.syncs != 1 {
		t.Fatalf("same snapshot synced %d times, want 1", repo.syncs)
	}

	v.Profile = "FE"
	if err := svc.syncMembers(ctx, v); err != nil {
		t.Fatalf("syncMembers() returned error: %v", err)
	}
	if repo.syncs != 2 {
		t.Fatalf("changed snapshot synced %d times in total, want 2", repo.syncs)
	}
	if repo.last.UserName != v.Name || len(repo.last.Specs) != 4 {
		t.Errorf("unexpected sync payload: %+v", repo.last)
	}
}
