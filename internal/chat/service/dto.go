package service

import (
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/google/uuid"
)

// Viewer - пользователь, от имени которого идёт запрос: профиль из access-токена.
type Viewer struct {
	ID             string
	Name           string
	Role           string // Роль как в токене: student, teacher, admin
	Admin          bool   // Удаляет сообщения
	Staff          bool   // Админ или преподаватель: видит все чаты и пишет в них, не будучи участником
	Student        bool   // Стандартные чаты полагаются только студентам
	AcademicGroup  string
	Profile        string
	EnglishGroup   string
	GroupsAt       time.Time // Время снимка групп; нулевое - токен без него
	TokenExpiresAt time.Time
}

// SendMessageInput - сообщение, которое прислал клиент.
type SendMessageInput struct {
	ChatID        uuid.UUID
	ClientID      uuid.UUID // Ключ идемпотентности: повтор отдаёт то же сообщение
	Content       string
	AttachmentIDs []uuid.UUID // По порядку в сообщении, без повторов
}

// CreateAttachmentInput - заявка на вложение: что клиент собирается загрузить.
type CreateAttachmentInput struct {
	ChatID     uuid.UUID
	Name       string
	Size       int64
	Width      int
	Height     int
	DurationMS int
	Thumb      []byte
}

// AttachmentUpload - заведённое вложение и форма его загрузки в хранилище.
type AttachmentUpload struct {
	Attachment domain.Attachment
	Form       domain.UploadForm
}

// ChatView - чат в списке пользователя.
type ChatView struct {
	ID          uuid.UUID
	Kind        string
	Title       string // Для выдачи: у курсового с номером курса
	LastSeq     int64
	CanWrite    bool
	UnreadCount int64
	LastMessage *domain.Message // nil - сообщений нет
}
