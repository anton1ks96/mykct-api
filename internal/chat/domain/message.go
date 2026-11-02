package domain

import (
	"time"

	"github.com/google/uuid"
)

// Message - сообщение чата.
type Message struct {
	ChatID     uuid.UUID
	Seq        int64     // Номер в чате, без дыр и в порядке коммита
	ClientID   uuid.UUID // Ключ идемпотентности от клиента
	SenderID   string    // Логин отправителя
	SenderName string    // ФИО отправителя на момент отправки
	Content    string
	CreatedAt  time.Time
	DeletedAt  time.Time // Нулевое - не удалено
}

// Deleted сообщает, удалено ли сообщение администратором.
func (m *Message) Deleted() bool {
	return !m.DeletedAt.IsZero()
}

// MessageQuery - страница истории: последняя, старее BeforeSeq или новее
// AfterSeq. Нулевые границы не заданы.
type MessageQuery struct {
	BeforeSeq int64
	AfterSeq  int64
	Limit     int
}

// MessagePage - страница истории по возрастанию seq.
type MessagePage struct {
	Messages []Message
	HasMore  bool // Есть ли ещё в запрошенную сторону
}
