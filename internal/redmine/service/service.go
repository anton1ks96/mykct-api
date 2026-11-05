// Package service реализует юзкейсы модуля Redmine: привязку аккаунта, задачи
// и push об их изменениях.
package service

import (
	"context"
	"errors"
	"hash/fnv"
	"sync"
	"time"

	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/internal/redmine/repository"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

var log = logger.ComponentLogger("redmine.service")

// verifyEvery - сколько ключ считается проверенным для запросов API. Неверный
// ключ Redmine молча считает анонимом, поэтому проверка нужна отдельно.
const verifyEvery = 15 * time.Minute

// Sealer шифрует ключи API для хранения. Реализуется sealbox.Box.
type Sealer interface {
	Seal(plaintext []byte, owner string) ([]byte, error)
	Open(sealed []byte, owner string) ([]byte, error)
}

// Service - юзкейсы Redmine.
type Service struct {
	accounts      repository.Accounts
	notifications repository.Notifications
	redmine       repository.Redmine
	sealer        Sealer
	links         *LinkQueue
	students      ActiveStudents // Кого опрашивать: студенты с живыми сессиями
	notifier      Notifier       // nil - рассылки нет, опрос не запускается
	locks         *userLocks
	unlinks       unlinkMarks
	statuses      statusCache
	cfg           config.RedmineConfig
	now           func() time.Time
}

// NewService собирает сервис. links - очередь, которую auth наполняет при входе;
// notifier может быть nil.
func NewService(
	accounts repository.Accounts,
	notifications repository.Notifications,
	redmine repository.Redmine,
	sealer Sealer,
	links *LinkQueue,
	students ActiveStudents,
	notifier Notifier,
	cfg config.RedmineConfig,
) *Service {
	return &Service{
		accounts:      accounts,
		notifications: notifications,
		redmine:       redmine,
		sealer:        sealer,
		links:         links,
		students:      students,
		notifier:      notifier,
		locks:         &userLocks{},
		cfg:           cfg,
		now:           time.Now,
	}
}

// logFailure пишет ожидаемые отказы в warn, а неожиданные - в error (Sentry).
func logFailure(op *logger.LogOp, err error, msg string) {
	var validation *domain.ValidationError
	switch {
	case errors.Is(err, domain.ErrNotLinked),
		errors.Is(err, domain.ErrNotFound),
		errors.Is(err, domain.ErrInvalidCredentials),
		errors.Is(err, domain.ErrAccountMismatch),
		errors.Is(err, domain.ErrForbidden),
		errors.Is(err, domain.ErrIssueNotFound),
		errors.Is(err, domain.ErrProjectNotFound),
		errors.Is(err, domain.ErrNothingToUpdate),
		errors.Is(err, domain.ErrUnavailable),
		errors.As(err, &validation):
		op.Warn().Err(err).Msg(msg)
	default:
		op.Failed(err).Msg(msg)
	}
}

// requestContext ограничивает запрос клиента бюджетом: ответ, записанный после
// HTTP_WRITE_TIMEOUT, до клиента не дойдёт.
func (s *Service) requestContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if s.cfg.RequestBudget <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, s.cfg.RequestBudget)
}

// unlinkMarkTTL - сколько помнить отвязку: дольше любой очереди привязки.
const unlinkMarkTTL = time.Hour

// unlinkMarks - когда пользователи отвязывались: привязка из очереди по входу
// раньше отвязки не воскрешает ключ.
type unlinkMarks struct {
	mu sync.Mutex
	at map[string]time.Time
}

// markUnlinked запоминает отвязку и забывает старые.
func (s *Service) markUnlinked(userID string) {
	s.unlinks.mu.Lock()
	defer s.unlinks.mu.Unlock()

	now := s.now()
	if s.unlinks.at == nil {
		s.unlinks.at = make(map[string]time.Time)
	}
	for id, at := range s.unlinks.at {
		if now.Sub(at) > unlinkMarkTTL {
			delete(s.unlinks.at, id)
		}
	}
	s.unlinks.at[userID] = now
}

// unlinkedAfter сообщает, что пользователь отвязался после момента since.
func (s *Service) unlinkedAfter(userID string, since time.Time) bool {
	s.unlinks.mu.Lock()
	defer s.unlinks.mu.Unlock()

	at, ok := s.unlinks.at[userID]
	return ok && at.After(since)
}

// userLocks - замки по пользователю полосами по хэшу логина: одна привязка за
// раз, без растущей карты.
type userLocks [64]sync.Mutex

// lock берёт замок пользователя и возвращает функцию освобождения.
func (l *userLocks) lock(userID string) func() {
	h := fnv.New32a()
	_, _ = h.Write([]byte(userID))
	m := &l[h.Sum32()%uint32(len(l))]
	m.Lock()
	return m.Unlock
}
