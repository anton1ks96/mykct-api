package handler

import (
	"encoding/base64"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/service"
)

// messagesRequest - страница истории из query-строки.
type messagesRequest struct {
	BeforeSeq int64 `form:"before_seq" binding:"omitempty,min=1"`
	AfterSeq  int64 `form:"after_seq" binding:"omitempty,min=1"`
	Limit     int   `form:"limit" binding:"omitempty,min=1,max=100"`
}

// sendMessageRequest - сообщение от клиента. Длина текста в символах
// проверяется сервисом, здесь - только грубый предел в байтах. UUID
// разбираются uuid.Parse: тег uuid валидатора не пускает верхний регистр, а
// iOS шлёт именно его.
type sendMessageRequest struct {
	ClientID      string   `json:"client_id" binding:"required"`
	Content       string   `json:"content" binding:"max=65536"`
	AttachmentIDs []string `json:"attachment_ids" binding:"max=10"`
}

// createAttachmentRequest - заявка на вложение. Тип файла сервер выводит из
// расширения имени, превью - base64 JPEG до 4 КБ.
type createAttachmentRequest struct {
	Name       string `json:"name" binding:"required,max=1024"`
	Size       int64  `json:"size" binding:"required,min=1"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	DurationMS int    `json:"duration_ms"`
	Thumb      string `json:"thumb" binding:"max=8192"`
}

// uploadResponse - форма presigned POST: всё из fields и файл последним полем.
type uploadResponse struct {
	URL       string            `json:"url"`
	Fields    map[string]string `json:"fields"`
	ExpiresAt string            `json:"expires_at"`
}

// attachmentCreatedResponse - заведённое вложение и куда грузить файл.
type attachmentCreatedResponse struct {
	ID     string         `json:"id"`
	Kind   string         `json:"kind"`
	MIME   string         `json:"mime"`
	Upload uploadResponse `json:"upload"`
}

// attachmentResponse - вложение в сообщении. Нули размеров и пустое превью
// уходят как null: «не задано», а не «ноль».
type attachmentResponse struct {
	ID           string  `json:"id"`
	Kind         string  `json:"kind"`
	MIME         string  `json:"mime"`
	Name         string  `json:"name"`
	Size         int64   `json:"size"`
	Width        *int    `json:"width"`
	Height       *int    `json:"height"`
	DurationMS   *int    `json:"duration_ms"`
	Thumb        *string `json:"thumb"`
	URL          string  `json:"url"`
	URLExpiresAt string  `json:"url_expires_at"`
}

// readRequest - до какого сообщения чат прочитан.
type readRequest struct {
	Seq int64 `json:"seq" binding:"min=1"`
}

// memberResponse - участник чата.
type memberResponse struct {
	ID   string `json:"id"`   // Логин
	Name string `json:"name"` // ФИО
	Role string `json:"role"` // student, teacher, admin
}

// membersResponse - участники чата по имени.
type membersResponse struct {
	Members []memberResponse `json:"members"`
}

// newMembersResponse переводит участников в ответ.
func newMembersResponse(members []domain.Member) membersResponse {
	resp := membersResponse{Members: make([]memberResponse, 0, len(members))}
	for _, m := range members {
		resp.Members = append(resp.Members, memberResponse{ID: m.UserID, Name: m.UserName, Role: m.UserRole})
	}
	return resp
}

// senderResponse - отправитель сообщения.
type senderResponse struct {
	ID   string `json:"id"`   // Логин
	Name string `json:"name"` // ФИО на момент отправки
}

// messageResponse - сообщение в ответах и событиях.
type messageResponse struct {
	ChatID      string               `json:"chat_id"`
	Seq         int64                `json:"seq"`
	ClientID    string               `json:"client_id"`
	Sender      senderResponse       `json:"sender"`
	Content     string               `json:"content"`
	CreatedAt   string               `json:"created_at"`
	Deleted     bool                 `json:"deleted"`
	Attachments []attachmentResponse `json:"attachments"`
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

// tombstoneResponse - удалённое сообщение в истории: по нему клиент видит, что
// дыра в seq - удаление, а не потеря.
type tombstoneResponse struct {
	ChatID  string `json:"chat_id"`
	Seq     int64  `json:"seq"`
	Deleted bool   `json:"deleted"`
}

// messagesResponse - страница истории по возрастанию seq. Элемент - сообщение
// или надгробие.
type messagesResponse struct {
	Messages []any `json:"messages"`
	HasMore  bool  `json:"has_more"`
}

// newMessagesResponse переводит страницу истории в ответ.
func newMessagesResponse(page *domain.MessagePage) messagesResponse {
	resp := messagesResponse{Messages: make([]any, 0, len(page.Messages)), HasMore: page.HasMore}
	for i := range page.Messages {
		resp.Messages = append(resp.Messages, newMessageOrTombstone(&page.Messages[i]))
	}

	return resp
}

// newMessageOrTombstone переводит сообщение в ответ, удалённое - в надгробие:
// так его видят и история, и повтор отправки после удаления.
func newMessageOrTombstone(msg *domain.Message) any {
	if msg.Deleted() {
		return tombstoneResponse{ChatID: msg.ChatID.String(), Seq: msg.Seq, Deleted: true}
	}
	return newMessageResponse(msg)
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
		Attachments: newAttachmentResponses(msg.Attachments),
	}
}

// newAttachmentResponses переводит вложения в ответ; пустой список - [], не null.
func newAttachmentResponses(atts []domain.Attachment) []attachmentResponse {
	resp := make([]attachmentResponse, 0, len(atts))
	for i := range atts {
		att := &atts[i]

		item := attachmentResponse{
			ID:           att.ID.String(),
			Kind:         att.Kind,
			MIME:         att.MIME,
			Name:         att.Name,
			Size:         att.Size,
			Width:        positive(att.Width),
			Height:       positive(att.Height),
			DurationMS:   positive(att.DurationMS),
			URL:          att.URL,
			URLExpiresAt: formatTime(att.URLExpiresAt),
		}
		if len(att.Thumb) > 0 {
			thumb := base64.StdEncoding.EncodeToString(att.Thumb)
			item.Thumb = &thumb
		}

		resp = append(resp, item)
	}

	return resp
}

// newAttachmentCreatedResponse переводит заведённое вложение и форму в ответ.
func newAttachmentCreatedResponse(upload *service.AttachmentUpload) attachmentCreatedResponse {
	return attachmentCreatedResponse{
		ID:   upload.Attachment.ID.String(),
		Kind: upload.Attachment.Kind,
		MIME: upload.Attachment.MIME,
		Upload: uploadResponse{
			URL:       upload.Form.URL,
			Fields:    upload.Form.Fields,
			ExpiresAt: formatTime(upload.Form.ExpiresAt),
		},
	}
}

// positive - указатель на положительное значение, иначе nil.
func positive(v int) *int {
	if v <= 0 {
		return nil
	}
	return &v
}

// formatTime - RFC3339 в UTC без долей секунды: клиенты разбирают его
// стандартным ISO 8601 без настройки.
func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
