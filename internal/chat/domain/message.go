package domain

import (
	"time"

	"github.com/google/uuid"
)

// Message - сообщение чата.
type Message struct {
	ChatID      uuid.UUID
	Seq         int64     // Номер в чате, без дыр и в порядке коммита
	ClientID    uuid.UUID // Ключ идемпотентности от клиента
	SenderID    string    // Логин отправителя
	SenderName  string    // ФИО отправителя на момент отправки
	Content     string
	CreatedAt   time.Time
	DeletedAt   time.Time    // Нулевое - не удалено
	Attachments []Attachment // По порядку в сообщении
}

// Deleted сообщает, удалено ли сообщение администратором.
func (m *Message) Deleted() bool {
	return !m.DeletedAt.IsZero()
}

// Типы событий потока.
const (
	// EventMessage - новое сообщение.
	EventMessage = "message"
	// EventMessageDeleted - администратор удалил сообщение.
	EventMessageDeleted = "message_deleted"
	// EventRead - пользователь прочитал чат на другом устройстве.
	EventRead = "read"
)

// Event - событие чата для открытых потоков.
type Event struct {
	Type    string
	ChatID  uuid.UUID
	Seq     int64    // Номер удалённого или прочитанного сообщения
	Message *Message // Для EventMessage
}

// ChatCursor - последний номер сообщения чата: по нему клиент видит, отстал ли он.
type ChatCursor struct {
	ChatID  uuid.UUID
	LastSeq int64
}

// MessageQuery - страница истории: последняя, старее BeforeSeq или новее
// AfterSeq.
type MessageQuery struct {
	BeforeSeq int64  // 0 - не задан
	AfterSeq  *int64 // nil - не задан, 0 - с начала чата
	Limit     int
}

// MessagePage - страница истории по возрастанию seq.
type MessagePage struct {
	Messages []Message
	HasMore  bool // Есть ли ещё в запрошенную сторону
}
