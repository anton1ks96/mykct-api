package domain

import (
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Виды вложений.
const (
	// AttachmentImage - фото, показывается в пузыре.
	AttachmentImage = "image"
	// AttachmentVideo - видео, показывается в пузыре.
	AttachmentVideo = "video"
	// AttachmentFile - документ, скачивается.
	AttachmentFile = "file"
)

// Состояния вложения.
const (
	// AttachmentPending - ссылка на загрузку выдана, файл ещё не проверен.
	AttachmentPending = "pending"
	// AttachmentReady - файл проверен и скопирован в постоянный ключ.
	AttachmentReady = "ready"
)

// Attachment - файл сообщения.
type Attachment struct {
	ID         uuid.UUID
	ChatID     uuid.UUID
	UploaderID string
	Kind       string // AttachmentImage, AttachmentVideo или AttachmentFile
	MIME       string // Выведен сервером из расширения, клиенту не доверяем
	Name       string
	Size       int64 // Заявленный размер: по нему квота и политика загрузки
	Width      int   // Для раскладки пузыря до загрузки; 0 - не задано
	Height     int
	DurationMS int
	Thumb      []byte // Маленькое превью от клиента
	StorageKey string
	Status     string
	MessageSeq int64 // 0 - ещё не отправлено
	Position   int   // Порядок в сообщении
	CreatedAt  time.Time
	ExpiresAt  time.Time // До какого момента ждём отправки

	URL          string // Presigned-ссылка на скачивание; заполняет сервис при выдаче
	URLExpiresAt time.Time
}

// MessageKey - адрес сообщения: чат и номер.
type MessageKey struct {
	ChatID uuid.UUID
	Seq    int64
}

// UploadForm - форма presigned POST: клиент шлёт Fields и файл последним полем.
type UploadForm struct {
	URL       string
	Fields    map[string]string
	ExpiresAt time.Time
}

// Quota - сколько байт пользователь может загрузить за скользящие сутки и
// неделю. Нули - без ограничений.
type Quota struct {
	DayBytes  int64
	WeekBytes int64
}

// Limited сообщает, ограничена ли квота.
func (q Quota) Limited() bool {
	return q.DayBytes > 0 || q.WeekBytes > 0
}

// Окна квоты.
const (
	// QuotaDay - скользящие сутки.
	QuotaDay = "day"
	// QuotaWeek - скользящие семь дней.
	QuotaWeek = "week"
)

// QuotaError - файл не влезает в квоту загрузчика.
type QuotaError struct {
	Window string // QuotaDay или QuotaWeek
	Limit  int64
	Used   int64
}

// Error описывает превышение для логов.
func (e *QuotaError) Error() string {
	return fmt.Sprintf("media quota exceeded: %s window, used %d of %d bytes", e.Window, e.Used, e.Limit)
}

// Is делает QuotaError сравнимой с ErrQuotaExceeded через errors.Is.
func (e *QuotaError) Is(target error) bool {
	return target == ErrQuotaExceeded
}

// AttachmentFieldError - заявка на вложение не годится из-за поля Field. Имя
// поля - как в API: по нему клиент показывает причину.
type AttachmentFieldError struct {
	Field string
}

// Error описывает отказ для логов.
func (e *AttachmentFieldError) Error() string {
	return "invalid attachment field " + e.Field
}

// Is делает AttachmentFieldError сравнимой с ErrInvalidAttachment через errors.Is.
func (e *AttachmentFieldError) Is(target error) bool {
	return target == ErrInvalidAttachment
}

// NotUploadedError - какие вложения сообщения не загружены: перезаливать
// клиенту нужно только их.
type NotUploadedError struct {
	IDs []uuid.UUID
}

// Error описывает отказ для логов.
func (e *NotUploadedError) Error() string {
	return fmt.Sprintf("%d attachments are not uploaded", len(e.IDs))
}

// Is делает NotUploadedError сравнимой с ErrAttachmentNotUploaded через errors.Is.
func (e *NotUploadedError) Is(target error) bool {
	return target == ErrAttachmentNotUploaded
}
