package service

import (
	"context"
	"testing"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/hub"
	"github.com/google/uuid"
)

// changingChats отдаёт наборы номеров по очереди: состав чатов меняется между
// чтениями, последний набор - уже устоявшийся.
type changingChats struct {
	*chatsStub
	reads [][]domain.ChatCursor
	n     int
}

func (s *changingChats) Cursors(context.Context, string, bool) ([]domain.ChatCursor, error) {
	cursors := s.reads[min(s.n, len(s.reads)-1)]
	s.n++
	return cursors, nil
}

// TestSubscribeFollowsMembershipChange - если состав сменился между чтением
// набора и подпиской, поток подписан на новый набор, а не на старый.
func TestSubscribeFollowsMembershipChange(t *testing.T) {
	old, fresh := uuid.New(), uuid.New()
	chats := &changingChats{chatsStub: &chatsStub{}, reads: [][]domain.ChatCursor{{{ChatID: old}}, {{ChatID: fresh}}}}
	events := hub.New(8, 5)
	svc := NewService(chats, &messagesStub{}, &attachmentsStub{}, &storageStub{}, events, nil, testConfig)

	sub, cursors, err := svc.Subscribe(context.Background(), student())
	if err != nil {
		t.Fatalf("Subscribe() returned error: %v", err)
	}
	if len(cursors) != 1 || cursors[0].ChatID != fresh {
		t.Errorf("ready cursors = %+v, want the fresh chat", cursors)
	}

	events.Publish(old, domain.Event{Type: domain.EventMessage, ChatID: old, Seq: 1})
	events.Publish(fresh, domain.Event{Type: domain.EventMessage, ChatID: fresh, Seq: 2})
	if ev := <-sub.Events(); ev.ChatID != fresh || len(sub.Events()) != 0 {
		t.Errorf("stream got %+v and %d more, want only the fresh chat", ev, len(sub.Events()))
	}
}

// TestSubscribeStaffGetsNewChats - поток администратора и преподавателя видит
// чат, которого не было при подписке.
func TestSubscribeStaffGetsNewChats(t *testing.T) {
	for _, v := range []*Viewer{admin(), teacher()} {
		events := hub.New(8, 5)
		svc := NewService(&chatsStub{}, &messagesStub{}, &attachmentsStub{}, &storageStub{}, events, nil, testConfig)

		sub, _, err := svc.Subscribe(context.Background(), v)
		if err != nil {
			t.Fatalf("Subscribe() by %s returned error: %v", v.Role, err)
		}

		created := uuid.New()
		events.Publish(created, domain.Event{Type: domain.EventMessage, ChatID: created, Seq: 1})
		if ev := <-sub.Events(); ev.ChatID != created {
			t.Errorf("%s stream got %+v, want the new chat", v.Role, ev)
		}
	}
}
