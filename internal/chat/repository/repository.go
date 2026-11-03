// Package repository объявляет интерфейсы хранилищ модуля чатов.
package repository

import (
	"context"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/google/uuid"
)

// ChatRepository - чаты и их участники.
type ChatRepository interface {
	// SyncMembers переносит снимок групп пользователя в состав стандартных
	// чатов, заводя недостающие чаты. Снимок не новее применённого пропускается.
	SyncMembers(ctx context.Context, sync *domain.MemberSync) (domain.SyncResult, error)
	// ListByMember возвращает чаты пользователя с отметкой прочтения и последним
	// неудалённым сообщением.
	ListByMember(ctx context.Context, userID string) ([]domain.ChatSummary, error)
	// ListAll возвращает все чаты - для администратора, который не участник.
	ListAll(ctx context.Context) ([]domain.ChatSummary, error)
	// FindAccess возвращает чат и участие в нём пользователя; нет чата -
	// domain.ErrChatNotFound.
	FindAccess(ctx context.Context, chatID uuid.UUID, userID string) (*domain.ChatAccess, error)
	// Cursors возвращает последние номера чатов пользователя; all - всех чатов,
	// для администратора.
	Cursors(ctx context.Context, userID string, all bool) ([]domain.ChatCursor, error)
	// MemberIDs возвращает логины участников чата.
	MemberIDs(ctx context.Context, chatID uuid.UUID) ([]string, error)
	// Members возвращает участников чата по имени.
	Members(ctx context.Context, chatID uuid.UUID) ([]domain.Member, error)
	// MarkRead сдвигает отметку прочтения участника вперёд, не дальше
	// последнего сообщения. Возвращает новую отметку; false - не сдвинулась.
	MarkRead(ctx context.Context, chatID uuid.UUID, userID string, seq int64) (int64, bool, error)
}

// MessageRepository - сообщения чатов.
type MessageRepository interface {
	// Create добавляет сообщение со следующим номером чата и в той же
	// транзакции прикрепляет готовые вложения отправителя по порядку
	// attachmentIDs. Сообщение с тем же (отправитель, client_id) уже есть -
	// возвращает его и false. Не прикрепилось хоть одно вложение -
	// domain.ErrAttachmentNotUploaded, сообщения нет.
	Create(ctx context.Context, msg *domain.Message, attachmentIDs []uuid.UUID) (*domain.Message, bool, error)
	// FindByClientID возвращает уже отправленное сообщение по ключу
	// идемпотентности; нет - domain.ErrMessageNotFound.
	FindByClientID(ctx context.Context, chatID uuid.UUID, senderID string, clientID uuid.UUID) (*domain.Message, error)
	// List возвращает страницу истории; удалённые - без текста.
	List(ctx context.Context, chatID uuid.UUID, query domain.MessageQuery) (*domain.MessagePage, error)
	// MarkDeleted помечает сообщение удалённым; true - пометили сейчас, false -
	// уже было удалено. Нет сообщения - domain.ErrMessageNotFound.
	MarkDeleted(ctx context.Context, chatID uuid.UUID, seq int64, by string, at time.Time) (bool, error)
}

// AttachmentRepository - вложения сообщений.
type AttachmentRepository interface {
	// Reserve заводит вложение, если оно влезает в квоту загрузчика за сутки и
	// неделю. Проверка и вставка идут под замком пользователя, поэтому
	// параллельные загрузки квоту не обходят. Не влезает - *domain.QuotaError.
	Reserve(ctx context.Context, att *domain.Attachment, quota domain.Quota, now time.Time) error
	// FindUnbound возвращает неотправленные и непросроченные вложения
	// загрузчика в чате из списка ids.
	FindUnbound(ctx context.Context, chatID uuid.UUID, uploaderID string, ids []uuid.UUID, now time.Time) ([]domain.Attachment, error)
	// MarkReady отмечает файл проверенным и лежащим под постоянным ключом.
	// Строки уже нет или вложение отправлено - domain.ErrAttachmentNotUploaded.
	MarkReady(ctx context.Context, id uuid.UUID, storageKey string) error
	// SetStorageKey меняет ключ файла вложения: файл переехал.
	SetStorageKey(ctx context.Context, id uuid.UUID, storageKey string) error
	// ByMessages возвращает вложения сообщений по порядку внутри каждого.
	ByMessages(ctx context.Context, keys []domain.MessageKey) ([]domain.Attachment, error)
	// ListExpired возвращает до limit неотправленных просроченных вложений.
	ListExpired(ctx context.Context, now time.Time, limit int) ([]domain.Attachment, error)
	// DeleteExpired удаляет вложения из ids, если они всё ещё не отправлены и
	// просрочены. Файлы к этому времени уже удалены.
	DeleteExpired(ctx context.Context, ids []uuid.UUID, now time.Time) (int64, error)
}

// Storage - S3-хранилище файлов вложений.
type Storage interface {
	// PresignUpload выдаёт форму presigned POST под точный ключ, тип и размер.
	PresignUpload(ctx context.Context, key, mime string, size int64, expiresAt time.Time) (*domain.UploadForm, error)
	// Size возвращает размер загруженного объекта; нет объекта -
	// domain.ErrAttachmentNotUploaded.
	Size(ctx context.Context, key string) (int64, error)
	// Copy копирует объект в постоянный ключ: по живой ещё политике загрузки
	// отправленный файл уже не подменить. Нет объекта -
	// domain.ErrAttachmentNotUploaded.
	Copy(ctx context.Context, from, to string) error
	// PresignDownload выдаёт ссылку на скачивание с заданными типом и
	// Content-Disposition.
	PresignDownload(ctx context.Context, key, mime, disposition string, ttl time.Duration) (string, error)
	// Remove удаляет объекты; отсутствующие ошибкой не считаются.
	Remove(ctx context.Context, keys []string) error
}
