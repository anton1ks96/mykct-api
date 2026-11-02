// Package repository объявляет интерфейсы хранилищ модуля чатов.
package repository

import (
	"context"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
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
}
