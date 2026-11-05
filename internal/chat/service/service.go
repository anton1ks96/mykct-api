// Package service реализует юзкейсы чатов: стандартные чаты из снимка групп
// LDAP, сообщения и поток событий.
package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/hub"
	"github.com/anton1ks96/mykct-api/internal/chat/repository"
	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	"github.com/google/uuid"
)

var log = logger.ComponentLogger("chat.service")

// Service - юзкейсы чатов.
type Service struct {
	chats       repository.ChatRepository
	messages    repository.MessageRepository
	attachments repository.AttachmentRepository
	storage     repository.Storage // Файлы вложений; nil, пока чаты выключены
	events      *hub.Hub           // Раздача событий открытым потокам этого инстанса
	notifier    Notifier           // nil - рассылки нет: не задан ключ Firebase
	pushes      chan pushJob       // Очередь уведомлений для RunPushDispatcher
	cfg         config.ChatConfig
	now         func() time.Time

	mu     sync.Mutex
	synced map[string]syncState // Снимок, уже перенесённый этим процессом, по пользователю
}

// syncState - снимок групп, который уже сверен с составом чатов.
type syncState struct {
	groupsAt int64 // Unix-секунды: время в токене и так с точностью до секунды
	hash     string
}

// NewService собирает сервис чатов из хранилищ, хаба событий, рассылки и
// настроек. notifier может быть nil: тогда уведомлений о сообщениях нет.
func NewService(
	chats repository.ChatRepository,
	messages repository.MessageRepository,
	attachments repository.AttachmentRepository,
	storage repository.Storage,
	events *hub.Hub,
	notifier Notifier,
	cfg config.ChatConfig,
) *Service {
	return &Service{
		chats:       chats,
		messages:    messages,
		attachments: attachments,
		storage:     storage,
		events:      events,
		notifier:    notifier,
		pushes:      make(chan pushJob, pushQueueSize),
		cfg:         cfg,
		now:         time.Now,
		synced:      make(map[string]syncState),
	}
}

// access возвращает чат, который пользователь видит: участник или персонал
// (админ, преподаватель). Чужой чат неотличим от несуществующего.
func (s *Service) access(ctx context.Context, v *Viewer, chatID uuid.UUID) (*domain.Chat, error) {
	acc, err := s.chats.FindAccess(ctx, chatID, v.ID)
	if err != nil {
		return nil, err
	}
	if !acc.Member && !v.Staff {
		return nil, domain.ErrChatNotFound
	}

	return &acc.Chat, nil
}

// logFailure пишет ожидаемые отказы клиенту в warn, а неожиданные - в error:
// error-логи уезжают в Sentry, и чужому чату там не место.
func logFailure(op *logger.LogOp, err error, msg string) {
	switch {
	case errors.Is(err, domain.ErrChatNotFound),
		errors.Is(err, domain.ErrReadOnly),
		errors.Is(err, domain.ErrNotAdmin),
		errors.Is(err, domain.ErrMessageNotFound),
		errors.Is(err, domain.ErrEmptyMessage),
		errors.Is(err, domain.ErrMessageTooLong),
		errors.Is(err, domain.ErrInvalidContent),
		errors.Is(err, domain.ErrAttachmentTypeNotAllowed),
		errors.Is(err, domain.ErrAttachmentTooLarge),
		errors.Is(err, domain.ErrInvalidAttachment),
		errors.Is(err, domain.ErrQuotaExceeded),
		errors.Is(err, domain.ErrAttachmentNotUploaded):
		op.Warn().Err(err).Msg(msg)
	default:
		op.Failed(err).Msg(msg)
	}
}
