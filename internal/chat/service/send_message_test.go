package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/hub"
	"github.com/google/uuid"
)

// messagesStub запоминает созданные и удалённые сообщения и вложения к ним.
type messagesStub struct {
	created  []*domain.Message
	attached [][]uuid.UUID
	deleted  []int64
}

func (s *messagesStub) Create(_ context.Context, msg *domain.Message, attachmentIDs []uuid.UUID) (*domain.Message, bool, error) {
	created := *msg
	created.Seq = int64(len(s.created) + 1)
	s.created = append(s.created, &created)
	s.attached = append(s.attached, attachmentIDs)
	return &created, true, nil
}

func (s *messagesStub) FindByClientID(_ context.Context, _ uuid.UUID, senderID string, clientID uuid.UUID) (*domain.Message, error) {
	for _, msg := range s.created {
		if msg.SenderID == senderID && msg.ClientID == clientID {
			return msg, nil
		}
	}
	return nil, domain.ErrMessageNotFound
}

func (s *messagesStub) List(context.Context, uuid.UUID, domain.MessageQuery) (*domain.MessagePage, error) {
	return &domain.MessagePage{}, nil
}

func (s *messagesStub) MarkDeleted(_ context.Context, _ uuid.UUID, seq int64, _ string, _ time.Time) (bool, error) {
	s.deleted = append(s.deleted, seq)
	return true, nil
}

// chatAccess собирает чат с политикой записи и участием пользователя.
func chatAccess(policy string, member bool) *domain.ChatAccess {
	return &domain.ChatAccess{
		Chat:   domain.Chat{ID: uuid.New(), Kind: domain.KindGroup, WritePolicy: policy},
		Member: member,
	}
}

// admin собирает администратора без групп.
func admin() *Viewer {
	return &Viewer{ID: "admin1", Name: "Администратор", Role: "admin", Admin: true, Staff: true}
}

// teacher собирает преподавателя: видит и пишет как админ, но не удаляет.
func teacher() *Viewer {
	return &Viewer{ID: "teacher1", Name: "Преподаватель", Role: "teacher", Staff: true}
}

// TestSendMessageAccess - участник пишет в чат участников, в канал курса -
// только персонал, чужой чат неотличим от несуществующего.
func TestSendMessageAccess(t *testing.T) {
	for _, tc := range []struct {
		name   string
		access *domain.ChatAccess
		viewer *Viewer
		want   error
	}{
		{"участник в чате группы", chatAccess(domain.WriteMembers, true), student(), nil},
		{"участник в канале курса", chatAccess(domain.WriteAdmins, true), student(), domain.ErrReadOnly},
		{"админ в канале курса", chatAccess(domain.WriteAdmins, false), admin(), nil},
		{"преподаватель в канале курса", chatAccess(domain.WriteAdmins, false), teacher(), nil},
		{"чужой чат", chatAccess(domain.WriteMembers, false), student(), domain.ErrChatNotFound},
		{"чата нет", nil, student(), domain.ErrChatNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			messages := &messagesStub{}
			svc := newTestService(&chatsStub{access: tc.access}, messages)

			msg, err := svc.SendMessage(context.Background(), tc.viewer, SendMessageInput{
				ChatID:   uuid.New(),
				ClientID: uuid.New(),
				Content:  "  привет  ",
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("SendMessage() error = %v, want %v", err, tc.want)
			}
			if tc.want == nil && (msg.Content != "привет" || msg.SenderID != tc.viewer.ID) {
				t.Errorf("SendMessage() stored %+v, want trimmed text from sender", msg)
			}
			if tc.want != nil && len(messages.created) != 0 {
				t.Errorf("rejected message was stored: %+v", messages.created)
			}
		})
	}
}

// TestSendMessageContent - пустой и длинный текст отвергаются, длина считается
// в символах, а не в байтах.
func TestSendMessageContent(t *testing.T) {
	for _, tc := range []struct {
		content string
		want    error
	}{
		{" \n ", domain.ErrEmptyMessage},
		{"ровно10сим", nil},
		{"одиннадцать", domain.ErrMessageTooLong},
		{"a\x00b", domain.ErrInvalidContent},
	} {
		svc := newTestService(&chatsStub{access: chatAccess(domain.WriteMembers, true)}, &messagesStub{})

		_, err := svc.SendMessage(context.Background(), student(), SendMessageInput{
			ChatID:   uuid.New(),
			ClientID: uuid.New(),
			Content:  tc.content,
		})
		if !errors.Is(err, tc.want) {
			t.Errorf("SendMessage(%q) error = %v, want %v", tc.content, err, tc.want)
		}
	}
}

// TestDeleteMessageAdminOnly - удаляет только администратор, и ему не нужно
// быть участником; преподаватель, хоть и видит все чаты, не удаляет.
func TestDeleteMessageAdminOnly(t *testing.T) {
	messages := &messagesStub{}
	svc := newTestService(&chatsStub{access: chatAccess(domain.WriteMembers, true)}, messages)
	ctx := context.Background()

	if err := svc.DeleteMessage(ctx, student(), uuid.New(), 3); !errors.Is(err, domain.ErrNotAdmin) {
		t.Fatalf("DeleteMessage() by student error = %v, want ErrNotAdmin", err)
	}

	svc = newTestService(&chatsStub{access: chatAccess(domain.WriteMembers, false)}, messages)
	if err := svc.DeleteMessage(ctx, teacher(), uuid.New(), 3); !errors.Is(err, domain.ErrNotAdmin) {
		t.Fatalf("DeleteMessage() by teacher error = %v, want ErrNotAdmin", err)
	}
	if err := svc.DeleteMessage(ctx, admin(), uuid.New(), 3); err != nil {
		t.Fatalf("DeleteMessage() by admin returned error: %v", err)
	}
	if len(messages.deleted) != 1 || messages.deleted[0] != 3 {
		t.Errorf("deleted = %v, want [3]", messages.deleted)
	}
}

// cancelingMessages отменяет контекст запроса сразу после записи: клиент оборвал
// соединение после COMMIT.
type cancelingMessages struct {
	*messagesStub
	cancel context.CancelFunc
}

func (s *cancelingMessages) Create(ctx context.Context, msg *domain.Message, ids []uuid.UUID) (*domain.Message, bool, error) {
	defer s.cancel()
	return s.messagesStub.Create(ctx, msg, ids)
}

// ctxAttachments, как и база, не отвечает по отменённому контексту.
type ctxAttachments struct {
	*attachmentsStub
}

func (s ctxAttachments) ByMessages(ctx context.Context, keys []domain.MessageKey) ([]domain.Attachment, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.attachmentsStub.ByMessages(ctx, keys)
}

// TestSendMessageSurvivesCancel - обрыв клиента после записи не отменяет
// событие, отметку прочтения своим устройствам и push: повтор их не разошлёт.
func TestSendMessageSurvivesCancel(t *testing.T) {
	access := chatAccess(domain.WriteMembers, true)
	attID := uuid.New()
	upload := uploadKey(access.ID, attID)
	atts := &attachmentsStub{
		unbound: []domain.Attachment{{ID: attID, ChatID: access.ID, Kind: domain.AttachmentImage, Size: 5,
			StorageKey: upload, Status: domain.AttachmentPending}},
		bound: []domain.Attachment{{ID: attID, ChatID: access.ID, MessageSeq: 1, StorageKey: fileKey(access.ID, attID)}},
	}
	notifier := &notifierStub{calls: make(chan notifierCall, 1)}
	events := hub.New(8, 5)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc := NewService(&chatsStub{access: access, members: []string{"i25s0001", "i25s0002"}},
		&cancelingMessages{messagesStub: &messagesStub{}, cancel: cancel}, ctxAttachments{atts},
		&storageStub{sizes: map[string]int64{upload: 5}}, events, notifier, testConfig)
	sub := events.Subscribe("i25s0001", []uuid.UUID{access.ID})

	dispatch, stop := context.WithCancel(context.Background())
	defer stop()
	go svc.RunPushDispatcher(dispatch)

	msg, err := svc.SendMessage(ctx, student(), SendMessageInput{ChatID: access.ID, ClientID: uuid.New(), AttachmentIDs: []uuid.UUID{attID}})
	if err != nil {
		t.Fatalf("SendMessage() returned error: %v", err)
	}
	if len(msg.Attachments) != 1 {
		t.Errorf("attachments = %+v, want the bound one", msg.Attachments)
	}

	for _, want := range []string{domain.EventMessage, domain.EventRead} {
		select {
		case ev := <-sub.Events():
			if ev.Type != want || ev.Seq != msg.Seq {
				t.Errorf("event = %+v, want %s of seq %d", ev, want, msg.Seq)
			}
		case <-time.After(time.Second):
			t.Fatalf("no %s event", want)
		}
	}
	select {
	case call := <-notifier.calls:
		if len(call.userIDs) != 1 || call.userIDs[0] != "i25s0002" {
			t.Errorf("push recipients = %v, want [i25s0002]", call.userIDs)
		}
	case <-time.After(time.Second):
		t.Fatal("no push within a second")
	}
}

// TestSendMessageRepeatOfDeleted - повтор отправки удалённого сообщения отдаёт
// его удалённым и без вложений, ничего не рассылая.
func TestSendMessageRepeatOfDeleted(t *testing.T) {
	access := chatAccess(domain.WriteMembers, true)
	clientID := uuid.New()
	messages := &messagesStub{created: []*domain.Message{{ChatID: access.ID, Seq: 1, ClientID: clientID,
		SenderID: "i25s0001", DeletedAt: time.Now()}}}
	atts := &attachmentsStub{bound: []domain.Attachment{{ID: uuid.New(), ChatID: access.ID, MessageSeq: 1}}}
	events := hub.New(8, 5)
	svc := NewService(&chatsStub{access: access}, messages, atts, &storageStub{}, events, nil, testConfig)
	sub := events.Subscribe("i25s0001", []uuid.UUID{access.ID})

	msg, err := svc.SendMessage(context.Background(), student(), SendMessageInput{ChatID: access.ID, ClientID: clientID, Content: "привет"})
	if err != nil {
		t.Fatalf("SendMessage() returned error: %v", err)
	}
	if !msg.Deleted() || len(msg.Attachments) != 0 || len(messages.created) != 1 {
		t.Errorf("repeat returned %+v, created %d, want the deleted one without attachments", msg, len(messages.created))
	}
	select {
	case ev := <-sub.Events():
		t.Errorf("repeat published %+v", ev)
	default:
	}
}

// TestDeleteMessageQuarantinesFiles - файлы удалённого сообщения переезжают
// под другой ключ, и выданные на старый ссылки больше не работают.
func TestDeleteMessageQuarantinesFiles(t *testing.T) {
	access := chatAccess(domain.WriteMembers, false)
	svc, _, atts, storage := mediaService(access)
	att := pending(access.ID, 10)
	att.StorageKey, att.MessageSeq = fileKey(access.ID, att.ID), 3
	atts.bound = []domain.Attachment{att}

	if err := svc.DeleteMessage(context.Background(), admin(), access.ID, 3); err != nil {
		t.Fatalf("DeleteMessage() returned error: %v", err)
	}

	quarantined := deletedKey(access.ID, att.ID)
	if storage.copied[att.StorageKey] != quarantined || atts.keys[att.ID] != quarantined {
		t.Errorf("copied %v, keys %v, want %s", storage.copied, atts.keys, quarantined)
	}
	if len(storage.removed) != 1 || storage.removed[0] != att.StorageKey {
		t.Errorf("removed %v, want the old key", storage.removed)
	}
}
