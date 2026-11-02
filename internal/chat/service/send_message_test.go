package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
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
	return &Viewer{ID: "admin1", Name: "Администратор", Role: "admin", Admin: true}
}

// TestSendMessageAccess - участник пишет в чат участников, в канал курса -
// только админ, чужой чат неотличим от несуществующего.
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
// быть участником.
func TestDeleteMessageAdminOnly(t *testing.T) {
	messages := &messagesStub{}
	svc := newTestService(&chatsStub{access: chatAccess(domain.WriteMembers, true)}, messages)
	ctx := context.Background()

	if err := svc.DeleteMessage(ctx, student(), uuid.New(), 3); !errors.Is(err, domain.ErrNotAdmin) {
		t.Fatalf("DeleteMessage() by student error = %v, want ErrNotAdmin", err)
	}

	svc = newTestService(&chatsStub{access: chatAccess(domain.WriteMembers, false)}, messages)
	if err := svc.DeleteMessage(ctx, admin(), uuid.New(), 3); err != nil {
		t.Fatalf("DeleteMessage() by admin returned error: %v", err)
	}
	if len(messages.deleted) != 1 || messages.deleted[0] != 3 {
		t.Errorf("deleted = %v, want [3]", messages.deleted)
	}
}
