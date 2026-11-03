package service

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/hub"
	notificationservice "github.com/anton1ks96/mykct-api/internal/notification/service"
	"github.com/google/uuid"
)

// notifierCall - одна рассылка, которую получил notifierStub.
type notifierCall struct {
	userIDs []string
	msg     notificationservice.Message
}

// notifierStub отдаёт рассылки в канал.
type notifierStub struct {
	calls chan notifierCall
}

func (s *notifierStub) NotifyUsers(_ context.Context, userIDs []string, msg notificationservice.Message) error {
	s.calls <- notifierCall{userIDs: userIDs, msg: msg}
	return nil
}

// TestPushAfterSend - о новом сообщении уведомляются участники чата, кроме
// отправителя, с группой по чату и данными для перехода.
func TestPushAfterSend(t *testing.T) {
	access := chatAccess(domain.WriteMembers, true)
	access.Title = "ИТ25-11"
	chats := &chatsStub{access: access, members: []string{"i25s0001", "i25s0002", "i25s0003"}}
	notifier := &notifierStub{calls: make(chan notifierCall, 1)}
	svc := NewService(chats, &messagesStub{}, &attachmentsStub{}, &storageStub{}, hub.New(8, 5), notifier, testConfig)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go svc.RunPushDispatcher(ctx)

	if _, err := svc.SendMessage(ctx, student(), SendMessageInput{ChatID: access.ID, ClientID: uuid.New(), Content: "привет"}); err != nil {
		t.Fatalf("SendMessage() returned error: %v", err)
	}

	select {
	case call := <-notifier.calls:
		if !slices.Equal(call.userIDs, []string{"i25s0002", "i25s0003"}) {
			t.Errorf("recipients = %v, want everyone but the sender", call.userIDs)
		}
		msg := call.msg
		if msg.Title != "ИТ25-11" || msg.Body != "Иванов Иван: привет" || msg.Thread != access.ID.String() ||
			msg.Channel != "chat" {
			t.Errorf("push = %+v", msg)
		}
		if msg.Data["type"] != "chat_message" || msg.Data["chat_id"] != access.ID.String() || msg.Data["seq"] != "1" {
			t.Errorf("push data = %v", msg.Data)
		}
	case <-time.After(time.Second):
		t.Fatal("no push within a second")
	}
}

// TestEnqueuePushNeverBlocks - без рассылки очередь не копится, а полная
// очередь теряет уведомление, но не держит отправителя.
func TestEnqueuePushNeverBlocks(t *testing.T) {
	access := chatAccess(domain.WriteMembers, true)
	msg := &domain.Message{ChatID: access.ID, Seq: 1}

	disabled := newTestService(&chatsStub{access: access}, &messagesStub{})
	disabled.enqueuePush(&access.Chat, msg)
	if len(disabled.pushes) != 0 {
		t.Errorf("push queued without notifier")
	}

	svc := NewService(&chatsStub{access: access}, &messagesStub{}, &attachmentsStub{}, &storageStub{}, hub.New(8, 5),
		&notifierStub{}, testConfig)
	done := make(chan struct{})
	go func() {
		for range pushQueueSize + 10 {
			svc.enqueuePush(&access.Chat, msg)
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("enqueuePush blocked on a full queue")
	}
}

// TestPushBody - имя и начало текста одной строкой, без текста - вид вложения.
func TestPushBody(t *testing.T) {
	long := strings.Repeat("я", 200)

	for _, tc := range []struct {
		msg  domain.Message
		want string
	}{
		{domain.Message{SenderName: "Иванов Иван", Content: "  привет\n\nвсем  "}, "Иванов Иван: привет всем"},
		{domain.Message{SenderName: "Иванов Иван", Attachments: []domain.Attachment{{Kind: domain.AttachmentVideo}}}, "Иванов Иван: Видео"},
		{domain.Message{SenderName: "Иванов Иван", Content: long}, "Иванов Иван: " + strings.Repeat("я", 150) + "…"},
	} {
		if got := pushBody(&tc.msg); got != tc.want {
			t.Errorf("pushBody() = %q, want %q", got, tc.want)
		}
	}
}

// TestDispatcherDrainsOnStop - остановленный диспетчер дорассылает очередь,
// а не бросает её: туда ещё пишут запросы, которые дренируются.
func TestDispatcherDrainsOnStop(t *testing.T) {
	access := chatAccess(domain.WriteMembers, true)
	notifier := &notifierStub{calls: make(chan notifierCall, pushQueueSize)}
	svc := NewService(&chatsStub{access: access, members: []string{"i25s0001", "i25s0002"}}, &messagesStub{},
		&attachmentsStub{}, &storageStub{}, hub.New(8, 5), notifier, testConfig)

	const queued = 8
	for seq := range queued {
		svc.enqueuePush(&access.Chat, &domain.Message{ChatID: access.ID, Seq: int64(seq + 1), SenderID: "i25s0001"})
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	svc.RunPushDispatcher(ctx)

	if got := len(notifier.calls); got != queued {
		t.Errorf("pushes sent = %d, want all %d queued", got, queued)
	}
}
