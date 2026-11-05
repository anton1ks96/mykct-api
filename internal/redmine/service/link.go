package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

// linkTimeout - сколько ждать Redmine на одну привязку: вход, проверка ключа, повтор.
const linkTimeout = 30 * time.Second

// linkJob - пароль для привязки. Живёт только в очереди и нигде не пишется.
type linkJob struct {
	userID   string
	password string
	queuedAt time.Time // Вход; отвязка позже него отменяет привязку из очереди
}

// LinkQueue - неблокирующая очередь привязки: auth отдаёт в неё пароль после
// входа. Реализует наблюдатель входа модуля auth.
type LinkQueue struct {
	jobs chan linkJob
}

// NewLinkQueue создаёт очередь на size заданий.
func NewLinkQueue(size int) *LinkQueue {
	return &LinkQueue{jobs: make(chan linkJob, size)}
}

// SignedIn ставит привязку в очередь и не ждёт: полная очередь - задание теряется,
// пользователь привяжется при следующем входе или вручную.
func (q *LinkQueue) SignedIn(userID, password string) {
	select {
	case q.jobs <- linkJob{userID: userID, password: password, queuedAt: time.Now()}:
	default:
		log.Warn().Str("user_id", userID).Msg("redmine link queue is full, link skipped")
	}
}

// RunLinker привязывает аккаунты из очереди, пока не отменят контекст. Задания,
// оставшиеся при остановке, бросаются вместе с паролями.
func (s *Service) RunLinker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-s.links.jobs:
			jobCtx, cancel := context.WithTimeout(ctx, linkTimeout)
			_, _ = s.link(jobCtx, job.userID, job.password, job.queuedAt)
			cancel()
		}
	}
}

// LinkWithPassword привязывает Redmine паролем, введённым в приложении. Логин -
// всегда логин приложения: чужую учётку так не привязать.
func (s *Service) LinkWithPassword(ctx context.Context, userID, password string) (*AccountView, error) {
	ctx, cancel := s.requestContext(ctx)
	defer cancel()

	account, err := s.link(ctx, userID, password, time.Time{})
	if err != nil {
		return nil, err
	}
	return accountView(account), nil
}

// Account возвращает состояние привязки. Устаревшая проверка ключа повторяется:
// ключ, сброшенный в вебе Redmine, показывается непривязанным.
func (s *Service) Account(ctx context.Context, userID string) (*AccountView, error) {
	op := logger.NewLogOp(ctx, log, "Account")
	ctx, cancel := s.requestContext(ctx)
	defer cancel()

	account, err := s.openAccount(ctx, userID)
	if err == nil && s.now().Sub(account.VerifiedAt) >= verifyEvery {
		// Недоступный Redmine не отвязывает: состояние берётся из базы
		if verr := s.verify(ctx, account); errors.Is(verr, domain.ErrNotLinked) {
			err = verr
		}
	}
	if errors.Is(err, domain.ErrNotLinked) {
		return &AccountView{}, nil
	}
	if err != nil {
		logFailure(op, err, "failed to get redmine account")
		return nil, err
	}

	return accountView(account), nil
}

// Unlink удаляет привязку: ключ больше не хранится, push Redmine не приходят.
func (s *Service) Unlink(ctx context.Context, userID string) error {
	op := logger.NewLogOp(ctx, log, "Unlink")
	ctx, cancel := s.requestContext(ctx)
	defer cancel()

	// Под замком пользователя: идущая привязка не пересоздаст строку после удаления
	unlock := s.locks.lock(userID)
	defer unlock()
	s.markUnlinked(userID)

	if err := s.accounts.Delete(ctx, userID); err != nil {
		logFailure(op, err, "failed to unlink redmine account")
		return err
	}

	op.Completed().Str("user_id", userID).Msg("redmine account unlinked")

	return nil
}

// link входит в Redmine паролем, проверяет выданный ключ и сохраняет его
// зашифрованным. queuedAt - вход для привязки из очереди, нулевое - ручная привязка.
func (s *Service) link(ctx context.Context, userID, password string, queuedAt time.Time) (*domain.Account, error) {
	op := logger.NewLogOp(ctx, log, "Link")
	unlock := s.locks.lock(userID)
	defer unlock()

	// Отвязка после входа - последнее слово пользователя: вход её не отменяет
	if !queuedAt.IsZero() && s.unlinkedAfter(userID, queuedAt) {
		op.Info().Str("user_id", userID).Msg("redmine link skipped, unlinked after sign-in")
		return nil, domain.ErrNotLinked
	}

	// 1. Вход паролем и проверка ключа. Redmine создаёт ключ при первом
	// обращении и удаляет прежний: при гонке выданный ключ мог тут же сгореть
	var (
		user *domain.User
		err  error
	)
	serverTime := s.now()
	for attempt := 0; attempt < 2; attempt++ {
		user, serverTime, err = s.redmine.CurrentUserByPassword(ctx, userID, password)
		if err != nil {
			break
		}
		if user.APIKey == "" {
			err = fmt.Errorf("%w: no api key in the response", domain.ErrUnavailable)
			break
		}
		if _, _, err = s.redmine.CurrentUser(ctx, user.APIKey, false); !errors.Is(err, domain.ErrUnauthorized) {
			break
		}
		err = fmt.Errorf("%w: issued api key was revoked at once", domain.ErrUnavailable)
	}
	switch {
	case errors.Is(err, domain.ErrUnauthorized):
		op.Info().Str("user_id", userID).Msg("redmine did not accept the password")
		return nil, domain.ErrInvalidCredentials
	case err != nil:
		logFailure(op, err, "failed to link redmine account")
		return nil, err
	}

	// 2. Redmine узнаёт пользователя по логину, но учётка обязана быть его
	if !strings.EqualFold(user.Login, userID) {
		op.Warn().Str("user_id", userID).Int64("redmine_user_id", user.ID).Msg("redmine returned another login")
		return nil, domain.ErrAccountMismatch
	}

	// 3. Ключ в базу - только зашифрованным, логин входит в проверку целостности
	sealed, err := s.sealer.Seal([]byte(user.APIKey), userID)
	if err != nil {
		op.Failed(err).Str("user_id", userID).Msg("failed to seal redmine api key")
		return nil, err
	}

	now := s.now()
	account := &domain.Account{
		UserID:        userID,
		RedmineUserID: user.ID,
		RedmineName:   user.Name,
		APIKey:        user.APIKey,
		SealedKey:     sealed,
		State:         domain.AccountActive,
		PollCursor:    serverTime,
		VerifiedAt:    now,
		LinkedAt:      now,
		ExpiresAt:     now.Add(s.cfg.AccountTTL),
	}
	if err := s.accounts.Upsert(ctx, account); err != nil {
		op.Failed(err).Str("user_id", userID).Msg("failed to save redmine account")
		return nil, err
	}

	op.Completed().Str("user_id", userID).Int64("redmine_user_id", user.ID).Msg("redmine account linked")

	return account, nil
}

// activeAccount возвращает рабочую привязку с открытым ключом. Ключ, не
// проверенный дольше verifyEvery, проверяется заново.
func (s *Service) activeAccount(ctx context.Context, userID string) (*domain.Account, error) {
	account, err := s.openAccount(ctx, userID)
	if err != nil {
		return nil, err
	}

	if s.now().Sub(account.VerifiedAt) < verifyEvery {
		return account, nil
	}
	if err := s.verify(ctx, account); err != nil {
		return nil, err
	}

	return account, nil
}

// openAccount возвращает рабочую привязку с открытым ключом без проверки в Redmine.
func (s *Service) openAccount(ctx context.Context, userID string) (*domain.Account, error) {
	account, err := s.accounts.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	if account.State != domain.AccountActive {
		return nil, domain.ErrNotLinked
	}

	key, err := s.sealer.Open(account.SealedKey, userID)
	if err != nil {
		// Сменился REDMINE_KEY_SECRET или строка испорчена: ключ не восстановить
		log.Error().Err(err).Str("user_id", userID).Msg("failed to open redmine api key")
		s.invalidate(ctx, account)
		return nil, domain.ErrNotLinked
	}
	account.APIKey = string(key)

	return account, nil
}

// verify проверяет ключ через /users/current.json и продлевает привязку. Недоступный
// Redmine привязку не трогает, но запрос прерывается: основной вызов ждал бы так же.
func (s *Service) verify(ctx context.Context, account *domain.Account) error {
	_, _, err := s.redmine.CurrentUser(ctx, account.APIKey, false)
	switch {
	case errors.Is(err, domain.ErrUnauthorized):
		s.invalidate(ctx, account)
		return domain.ErrNotLinked
	case err != nil:
		return err
	}

	s.touch(ctx, account)

	return nil
}

// touch отмечает успешную проверку ключа и продлевает привязку.
func (s *Service) touch(ctx context.Context, account *domain.Account) {
	now := s.now()
	if err := s.accounts.Touch(ctx, account.UserID, now, now.Add(s.cfg.AccountTTL)); err != nil {
		log.Warn().Err(err).Str("user_id", account.UserID).Msg("failed to touch redmine account")
	}
	account.VerifiedAt = now
}

// invalidate выключает привязку с этим ключом: Redmine его больше не принимает.
func (s *Service) invalidate(ctx context.Context, account *domain.Account) {
	if err := s.accounts.MarkInvalid(ctx, account.UserID, account.SealedKey); err != nil {
		log.Warn().Err(err).Str("user_id", account.UserID).Msg("failed to invalidate redmine account")
		return
	}
	log.Info().Str("user_id", account.UserID).Msg("redmine api key rejected, account invalidated")
}

// redmineError переводит ошибку вызова Redmine: 401 выключает привязку, и
// клиент видит «не привязан».
func (s *Service) redmineError(ctx context.Context, account *domain.Account, err error) error {
	if errors.Is(err, domain.ErrUnauthorized) {
		s.invalidate(ctx, account)
		return domain.ErrNotLinked
	}
	return err
}

// accountView собирает ответ о привязке.
func accountView(account *domain.Account) *AccountView {
	return &AccountView{
		Linked:      true,
		RedmineUser: &domain.Ref{ID: account.RedmineUserID, Name: account.RedmineName},
	}
}
