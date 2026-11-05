package service

import (
	"context"
	"errors"
	"testing"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/hub"
	"github.com/google/uuid"
)

// TestMarkReadPublishesToOwnStreams - сдвиг отметки уходит всем потокам
// пользователя, повтор той же отметки - никуда.
func TestMarkReadPublishesToOwnStreams(t *testing.T) {
	access := chatAccess(domain.WriteMembers, true)
	events := hub.New(8, 5)
	svc := NewService(&chatsStub{access: access}, &messagesStub{}, &attachmentsStub{}, &storageStub{}, events, nil, testConfig)
	phone := events.Subscribe("i25s0001", nil)
	tablet := events.Subscribe("i25s0001", nil)
	other := events.Subscribe("i25s0002", nil)
	ctx := context.Background()

	if err := svc.MarkRead(ctx, student(), access.ID, 7); err != nil {
		t.Fatalf("MarkRead() returned error: %v", err)
	}
	if err := svc.MarkRead(ctx, student(), access.ID, 7); err != nil {
		t.Fatalf("repeated MarkRead() returned error: %v", err)
	}

	for name, sub := range map[string]*hub.Subscriber{"phone": phone, "tablet": tablet} {
		if len(sub.Events()) != 1 {
			t.Fatalf("%s got %d read events, want 1", name, len(sub.Events()))
		}
		if ev := <-sub.Events(); ev.Type != domain.EventRead || ev.Seq != 7 || ev.ChatID != access.ID {
			t.Errorf("%s got %+v", name, ev)
		}
	}
	if len(other.Events()) != 0 {
		t.Errorf("another user got the read event")
	}
}

// TestMarkReadAccess - чужой чат неотличим от несуществующего, у персонала без
// участия отметки нет и ошибки тоже.
func TestMarkReadAccess(t *testing.T) {
	ctx := context.Background()

	foreign := newTestService(&chatsStub{access: chatAccess(domain.WriteMembers, false)}, &messagesStub{})
	if err := foreign.MarkRead(ctx, student(), uuid.New(), 3); !errors.Is(err, domain.ErrChatNotFound) {
		t.Errorf("MarkRead() in foreign chat error = %v, want ErrChatNotFound", err)
	}

	for _, v := range []*Viewer{admin(), teacher()} {
		chats := &chatsStub{access: chatAccess(domain.WriteMembers, false)}
		if err := newTestService(chats, &messagesStub{}).MarkRead(ctx, v, uuid.New(), 3); err != nil {
			t.Errorf("MarkRead() by %s returned error: %v", v.Role, err)
		}
		if chats.read != 0 {
			t.Errorf("%s read mark stored: %d", v.Role, chats.read)
		}
	}
}

// TestListMembersAccess - участников видят участник и персонал, чужак - нет.
func TestListMembersAccess(t *testing.T) {
	ctx := context.Background()
	members := []string{"i25s0001", "i25s0002"}

	member := newTestService(&chatsStub{access: chatAccess(domain.WriteMembers, true), members: members}, &messagesStub{})
	if got, err := member.ListMembers(ctx, student(), uuid.New()); err != nil || len(got) != 2 {
		t.Errorf("ListMembers() by member = %v, %v", got, err)
	}

	foreign := newTestService(&chatsStub{access: chatAccess(domain.WriteMembers, false), members: members}, &messagesStub{})
	if _, err := foreign.ListMembers(ctx, student(), uuid.New()); !errors.Is(err, domain.ErrChatNotFound) {
		t.Errorf("ListMembers() by stranger error = %v, want ErrChatNotFound", err)
	}
	for _, v := range []*Viewer{admin(), teacher()} {
		if got, err := foreign.ListMembers(ctx, v, uuid.New()); err != nil || len(got) != 2 {
			t.Errorf("ListMembers() by %s = %v, %v", v.Role, got, err)
		}
	}
}
