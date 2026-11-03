// Package hub раздаёт события чатов открытым потокам SSE. Живёт в памяти
// одного инстанса. Подписка, отписка и рассылка идут под одним мьютексом, а
// канал событий не закрывается никогда: о выбивании поток узнаёт по Done.
// Так не бывает отправки в закрытый канал, на которой падал stk-autoliga.
package hub

import (
	"slices"
	"sync"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	"github.com/google/uuid"
)

var log = logger.ComponentLogger("chat.hub")

// Subscriber - открытый поток пользователя.
type Subscriber struct {
	userID string
	chats  []uuid.UUID
	all    bool // Поток администратора: события всех чатов, и созданных после подписки
	events chan domain.Event
	done   chan struct{}
	closed bool // Под мьютексом хаба
}

// Events - события чатов потока.
func (s *Subscriber) Events() <-chan domain.Event {
	return s.events
}

// Done закрывается, когда хаб выбил поток: переполнился буфер, сменилось
// членство или пользователь открыл лишний поток. Клиент переподключится.
func (s *Subscriber) Done() <-chan struct{} {
	return s.done
}

// Hub - подписки потоков на чаты.
type Hub struct {
	mu      sync.Mutex
	byChat  map[uuid.UUID]map[*Subscriber]struct{}
	all     map[*Subscriber]struct{} // Потоки на все чаты
	byUser  map[string][]*Subscriber // В порядке открытия: первым выбивается старый
	buffer  int
	perUser int
}

// New создаёт хаб с буфером событий на поток и пределом потоков на пользователя.
func New(buffer, perUser int) *Hub {
	return &Hub{
		buffer:  max(buffer, 1),
		perUser: max(perUser, 1),
		byChat:  make(map[uuid.UUID]map[*Subscriber]struct{}),
		all:     make(map[*Subscriber]struct{}),
		byUser:  make(map[string][]*Subscriber),
	}
}

// Subscribe подписывает новый поток пользователя на чаты. Сверх предела
// выбивается самый старый поток: мёртвое мобильное соединение висит минутами,
// и иначе пользователь заблокировал бы сам себя.
func (h *Hub) Subscribe(userID string, chats []uuid.UUID) *Subscriber {
	return h.subscribe(&Subscriber{userID: userID, chats: slices.Clone(chats)})
}

// SubscribeAll подписывает поток администратора на все чаты, в том числе на
// те, что заведёт синхронизация после подписки.
func (h *Hub) SubscribeAll(userID string) *Subscriber {
	return h.subscribe(&Subscriber{userID: userID, all: true})
}

// subscribe регистрирует поток, выбивая лишние потоки пользователя.
func (h *Hub) subscribe(sub *Subscriber) *Subscriber {
	sub.events = make(chan domain.Event, h.buffer)
	sub.done = make(chan struct{})

	h.mu.Lock()
	defer h.mu.Unlock()

	for len(h.byUser[sub.userID]) >= h.perUser {
		log.Debug().Str("user_id", sub.userID).Msg("stream limit reached, dropping the oldest")
		h.drop(h.byUser[sub.userID][0])
	}

	h.byUser[sub.userID] = append(h.byUser[sub.userID], sub)
	if sub.all {
		h.all[sub] = struct{}{}
	}
	for _, chatID := range sub.chats {
		if h.byChat[chatID] == nil {
			h.byChat[chatID] = make(map[*Subscriber]struct{})
		}
		h.byChat[chatID][sub] = struct{}{}
	}

	return sub
}

// Unsubscribe снимает поток; уже выбитый - ничего не делает.
func (h *Hub) Unsubscribe(sub *Subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.drop(sub)
}

// Publish рассылает событие потокам чата. Отправка не ждёт: поток, который не
// успевает читать, выбивается - молча терять события нельзя.
func (h *Hub) Publish(chatID uuid.UUID, ev domain.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for sub := range h.byChat[chatID] {
		h.send(sub, ev)
	}
	for sub := range h.all {
		h.send(sub, ev)
	}
}

// PublishToUser рассылает событие всем потокам пользователя.
func (h *Hub) PublishToUser(userID string, ev domain.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()

	// Копия: send может выбить поток и поменять срез под циклом
	for _, sub := range slices.Clone(h.byUser[userID]) {
		h.send(sub, ev)
	}
}

// DropUser выбивает все потоки пользователя - при смене членства: подписка
// заново возьмёт новый набор чатов.
func (h *Hub) DropUser(userID string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for _, sub := range slices.Clone(h.byUser[userID]) {
		h.drop(sub)
	}
}

// send кладёт событие в буфер потока или выбивает поток. Вызывается под мьютексом.
func (h *Hub) send(sub *Subscriber, ev domain.Event) {
	select {
	case sub.events <- ev:
	default:
		log.Warn().Str("user_id", sub.userID).Msg("stream buffer overflow, dropping stream")
		h.drop(sub)
	}
}

// drop снимает поток со всех подписок и закрывает Done. Вызывается под мьютексом.
func (h *Hub) drop(sub *Subscriber) {
	if sub.closed {
		return
	}
	sub.closed = true
	close(sub.done)

	delete(h.all, sub)
	for _, chatID := range sub.chats {
		delete(h.byChat[chatID], sub)
		if len(h.byChat[chatID]) == 0 {
			delete(h.byChat, chatID)
		}
	}

	h.byUser[sub.userID] = slices.DeleteFunc(h.byUser[sub.userID], func(s *Subscriber) bool { return s == sub })
	if len(h.byUser[sub.userID]) == 0 {
		delete(h.byUser, sub.userID)
	}
}
