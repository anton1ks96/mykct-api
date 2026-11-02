package handler

import (
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/service"
)

// senderResponse - отправитель сообщения.
type senderResponse struct {
	ID   string `json:"id"`   // Логин
	Name string `json:"name"` // ФИО на момент отправки
}

// messageResponse - сообщение в ответах и событиях.
type messageResponse struct {
	ChatID      string         `json:"chat_id"`
	Seq         int64          `json:"seq"`
	ClientID    string         `json:"client_id"`
	Sender      senderResponse `json:"sender"`
	Content     string         `json:"content"`
	CreatedAt   string         `json:"created_at"`
	Deleted     bool           `json:"deleted"`
	Attachments []any          `json:"attachments"` // Пока всегда пустой: вложения - отдельная задача
}

// chatResponse - чат в списке.
type chatResponse struct {
	ID          string           `json:"id"`
	Kind        string           `json:"kind"`
	Title       string           `json:"title"`
	LastSeq     int64            `json:"last_seq"`
	CanWrite    bool             `json:"can_write"`
	UnreadCount int64            `json:"unread_count"`
	LastMessage *messageResponse `json:"last_message"` // null - сообщений нет
}

// chatsResponse - список чатов пользователя.
type chatsResponse struct {
	Chats []chatResponse `json:"chats"`
}

// newChatsResponse переводит чаты сервиса в ответ.
func newChatsResponse(chats []service.ChatView) chatsResponse {
	resp := chatsResponse{Chats: make([]chatResponse, 0, len(chats))}
	for i := range chats {
		chat := &chats[i]

		item := chatResponse{
			ID:          chat.ID.String(),
			Kind:        chat.Kind,
			Title:       chat.Title,
			LastSeq:     chat.LastSeq,
			CanWrite:    chat.CanWrite,
			UnreadCount: chat.UnreadCount,
		}
		if chat.LastMessage != nil {
			msg := newMessageResponse(chat.LastMessage)
			item.LastMessage = &msg
		}

		resp.Chats = append(resp.Chats, item)
	}

	return resp
}

// newMessageResponse переводит сообщение в ответ.
func newMessageResponse(msg *domain.Message) messageResponse {
	return messageResponse{
		ChatID:      msg.ChatID.String(),
		Seq:         msg.Seq,
		ClientID:    msg.ClientID.String(),
		Sender:      senderResponse{ID: msg.SenderID, Name: msg.SenderName},
		Content:     msg.Content,
		CreatedAt:   formatTime(msg.CreatedAt),
		Attachments: []any{},
	}
}

// formatTime - RFC3339 в UTC без долей секунды: клиенты разбирают его
// стандартным ISO 8601 без настройки.
func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
