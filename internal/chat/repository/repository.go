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
}

// MessageRepository - сообщения чатов.
type MessageRepository interface {
	// Create добавляет сообщение со следующим номером чата. Сообщение с тем же
	// (отправитель, client_id) уже есть - возвращает его и false.
	Create(ctx context.Context, msg *domain.Message) (*domain.Message, bool, error)
	// List возвращает страницу истории; удалённые - без текста.
	List(ctx context.Context, chatID uuid.UUID, query domain.MessageQuery) (*domain.MessagePage, error)
	// MarkDeleted помечает сообщение удалённым; true - пометили сейчас, false -
	// уже было удалено. Нет сообщения - domain.ErrMessageNotFound.
	MarkDeleted(ctx context.Context, chatID uuid.UUID, seq int64, by string, at time.Time) (bool, error)
}
