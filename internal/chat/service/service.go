// Package service реализует юзкейсы чатов: стандартные чаты из снимка групп
// LDAP, сообщения и поток событий.
package service

import (
	"sync"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/repository"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

var log = logger.ComponentLogger("chat.service")

// Service - юзкейсы чатов.
type Service struct {
	chats repository.ChatRepository
	now   func() time.Time

	mu     sync.Mutex
	synced map[string]syncState // Снимок, уже перенесённый этим процессом, по пользователю
}

// syncState - снимок групп, который уже сверен с составом чатов.
type syncState struct {
	groupsAt int64 // Unix-секунды: время в токене и так с точностью до секунды
	hash     string
}

// NewService собирает сервис чатов из хранилищ.
func NewService(chats repository.ChatRepository) *Service {
	return &Service{
		chats:  chats,
		now:    time.Now,
		synced: make(map[string]syncState),
	}
}
