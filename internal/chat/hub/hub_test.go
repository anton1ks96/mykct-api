package hub

import (
	"sync"
	"testing"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/google/uuid"
)

// closed сообщает, выбит ли поток.
func closed(sub *Subscriber) bool {
	select {
	case <-sub.Done():
		return true
	default:
		return false
	}
}

// TestPublishReachesChatStreams - событие чата получают все потоки его
// участников, включая второе устройство, и не получают потоки других чатов.
func TestPublishReachesChatStreams(t *testing.T) {
	h := New(4, 5)
	group, other := uuid.New(), uuid.New()

	phone := h.Subscribe("a", []uuid.UUID{group})
	tablet := h.Subscribe("a", []uuid.UUID{group, other})
	stranger := h.Subscribe("b", []uuid.UUID{other})

	h.Publish(group, domain.Event{Type: domain.EventMessage, ChatID: group, Seq: 1})

	for name, sub := range map[string]*Subscriber{"phone": phone, "tablet": tablet} {
		select {
		case ev := <-sub.Events():
			if ev.Seq != 1 {
				t.Errorf("%s got %+v", name, ev)
			}
		default:
			t.Errorf("%s got nothing", name)
		}
	}
	if len(stranger.Events()) != 0 {
		t.Errorf("stream of another chat got the event")
	}
}

// TestOverflowDropsStream - поток, который не читает, выбивается, а не теряет
// события молча; рассылка после этого не падает.
func TestOverflowDropsStream(t *testing.T) {
	h := New(2, 5)
	chat := uuid.New()
	slow := h.Subscribe("a", []uuid.UUID{chat})

	for seq := range 3 {
		h.Publish(chat, domain.Event{Type: domain.EventMessage, ChatID: chat, Seq: int64(seq)})
	}
	if !closed(slow) {
		t.Fatal("overflowed stream is still open")
	}

	h.Publish(chat, domain.Event{Type: domain.EventMessage, ChatID: chat, Seq: 4})
	h.Unsubscribe(slow)
}

// TestStreamLimitDropsOldest - сверх предела выбивается самый старый поток.
func TestStreamLimitDropsOldest(t *testing.T) {
	h := New(1, 2)
	chat := uuid.New()

	first := h.Subscribe("a", []uuid.UUID{chat})
	second := h.Subscribe("a", []uuid.UUID{chat})
	third := h.Subscribe("a", []uuid.UUID{chat})

	if !closed(first) || closed(second) || closed(third) {
		t.Fatalf("closed: first %v, second %v, third %v; want only first", closed(first), closed(second), closed(third))
	}
}

// TestDropUserAndPublishToUser - события пользователя доходят до всех его
// потоков, смена членства выбивает их все.
func TestDropUserAndPublishToUser(t *testing.T) {
	h := New(4, 5)
	chat := uuid.New()
	phone := h.Subscribe("a", []uuid.UUID{chat})
	tablet := h.Subscribe("a", []uuid.UUID{chat})
	other := h.Subscribe("b", []uuid.UUID{chat})

	h.PublishToUser("a", domain.Event{Type: domain.EventRead, ChatID: chat, Seq: 3})
	if len(phone.Events()) != 1 || len(tablet.Events()) != 1 || len(other.Events()) != 0 {
		t.Fatalf("read event went to wrong streams")
	}

	h.DropUser("a")
	if !closed(phone) || !closed(tablet) || closed(other) {
		t.Fatalf("DropUser closed wrong streams")
	}
}

// TestConcurrentUse - подписка, отписка и рассылка наперегонки без паник и
// гонок (прогон под -race).
func TestConcurrentUse(t *testing.T) {
	h := New(1, 3)
	chat := uuid.New()

	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			sub := h.Subscribe("a", []uuid.UUID{chat})
			h.Publish(chat, domain.Event{Type: domain.EventMessage, ChatID: chat, Seq: int64(i)})
			h.Unsubscribe(sub)
		}()
		go func() {
			defer wg.Done()
			h.Publish(chat, domain.Event{Type: domain.EventMessage, ChatID: chat, Seq: int64(i)})
			if i%10 == 0 {
				h.DropUser("a")
			}
		}()
	}
	wg.Wait()
}

// TestSubscribeAll - поток администратора получает события любого чата, в том
// числе заведённого после подписки, и выбивается наравне с остальными.
func TestSubscribeAll(t *testing.T) {
	h := New(4, 1)
	admin := h.SubscribeAll("admin1")

	h.Publish(uuid.New(), domain.Event{Type: domain.EventMessage, Seq: 7})
	if ev := <-admin.Events(); ev.Seq != 7 {
		t.Fatalf("admin stream got %+v, want seq 7", ev)
	}

	// Предел потоков действует и здесь: второй выбивает первый
	second := h.SubscribeAll("admin1")
	if !closed(admin) {
		t.Fatalf("first admin stream survived the limit")
	}

	h.Unsubscribe(second)
	h.Publish(uuid.New(), domain.Event{Type: domain.EventMessage, Seq: 8})
	if len(second.Events()) != 0 {
		t.Errorf("unsubscribed admin stream got an event")
	}
}
