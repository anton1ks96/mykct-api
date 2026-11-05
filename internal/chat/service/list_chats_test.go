package service

import (
	"context"
	"testing"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/google/uuid"
)

// TestListChatsStaffSeesAll - админ и преподаватель получают все чаты и пишут
// даже в курсовой, студент - только свои.
func TestListChatsStaffSeesAll(t *testing.T) {
	course := domain.ChatSummary{Chat: domain.Chat{
		ID: uuid.New(), Kind: domain.KindCourse, Title: "ИТ25", WritePolicy: domain.WriteAdmins,
	}}

	for _, v := range []*Viewer{admin(), teacher()} {
		svc := newTestService(&chatsStub{all: []domain.ChatSummary{course}}, &messagesStub{})
		views, err := svc.ListChats(context.Background(), v)
		if err != nil {
			t.Fatalf("ListChats() by %s returned error: %v", v.Role, err)
		}
		if len(views) != 1 || views[0].ID != course.ID || !views[0].CanWrite {
			t.Errorf("ListChats() by %s = %+v, want the course chat writable", v.Role, views)
		}
	}

	svc := newTestService(&chatsStub{all: []domain.ChatSummary{course}}, &messagesStub{})
	if views, err := svc.ListChats(context.Background(), student()); err != nil || len(views) != 0 {
		t.Errorf("ListChats() by student = %+v, %v, want only member chats", views, err)
	}
}
