package service

import (
	"context"
	"errors"
	"math/rand/v2"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	authdomain "github.com/anton1ks96/mykct-api/internal/auth/domain"
	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

// Опрос изменений.
const (
	// pollWorkers - сколько пользователей опрашивается параллельно.
	pollWorkers = 4
	// pollOverlap - насколько окно заходит назад за курсор: изменение, записанное
	// в Redmine с запозданием, всё равно попадёт; дубли отсекают ключи событий.
	pollOverlap = 5 * time.Minute
	// maxIssuePages - сколько страниц по 100 задач читать на один запрос за прогон.
	maxIssuePages = 5
	// keyCheckEvery - как часто опрос проверяет ключ: неверный ключ Redmine молча
	// считает анонимом, и опрос просто перестал бы видеть задачи.
	keyCheckEvery = time.Hour
	// watchStartupJitter - разброс первого прогона, чтобы перезапуск не бил по Redmine разом.
	watchStartupJitter = 30 * time.Second
	// pollFailureLimit - сколько опросов подряд с недоступным Redmine обрывают круг.
	pollFailureLimit = 3
)

// ActiveStudents - студенты с живыми сессиями. Узкий интерфейс потребителя:
// реализуется сервисом auth.
type ActiveStudents interface {
	ActiveStudents(ctx context.Context) ([]authdomain.ActiveStudent, error)
}

// RunWatcher опрашивает Redmine и рассылает push, пока не отменят контекст.
// Без рассылки (нет ключа Firebase) сразу выходит.
func (s *Service) RunWatcher(ctx context.Context) {
	if s.notifier == nil || s.students == nil {
		return
	}

	log.Info().Dur("interval", s.cfg.PollInterval).Msg("redmine watcher started")

	if !sleep(ctx, time.Duration(rand.Int64N(int64(watchStartupJitter)))) {
		log.Info().Msg("redmine watcher stopped")
		return
	}

	for {
		s.watchOnce(ctx)

		if !sleep(ctx, s.cfg.PollInterval) {
			log.Info().Msg("redmine watcher stopped")
			return
		}
	}
}

// watchOnce опрашивает привязки активных студентов пулом и рассылает накопленное.
func (s *Service) watchOnce(ctx context.Context) {
	op := logger.NewLogOp(ctx, log, "WatchOnce")

	students, err := s.students.ActiveStudents(ctx)
	if err != nil {
		op.Warn().Err(err).Msg("failed to list active students for redmine")
		return
	}
	ids := make([]string, 0, len(students))
	for _, st := range students {
		ids = append(ids, st.UserID)
	}

	accounts, err := s.accounts.Pollable(ctx, ids)
	if err != nil {
		op.Warn().Err(err).Msg("failed to list redmine accounts")
		return
	}

	// Наступившее с прошлого круга (напоминания с задержкой) не ждёт конца опроса
	sent := s.sendDue(ctx)

	// Несколько опросов подряд с недоступным Redmine - он лежит: остальные
	// аккаунты не ждут каждый свой таймаут
	var failures atomic.Int32
	jobs := make(chan domain.Account)
	var wg sync.WaitGroup
	for range pollWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for account := range jobs {
				if err := s.pollAccount(ctx, &account); err != nil {
					failures.Add(1)
				} else {
					failures.Store(0)
				}
			}
		}()
	}
	skipped := 0
	for i, account := range accounts {
		if failures.Load() >= pollFailureLimit || ctx.Err() != nil {
			skipped = len(accounts) - i
			break
		}
		select {
		case jobs <- account:
		case <-ctx.Done():
		}
	}
	close(jobs)
	wg.Wait()

	if ctx.Err() != nil {
		return
	}
	if skipped > 0 {
		op.Warn().Int("skipped", skipped).Msg("redmine is unavailable, poll round cut short")
	}

	sent += s.sendDue(ctx)

	op.Debug().Int("accounts", len(accounts)).Int("sent", sent).Msg("redmine watch finished")
}

// pollAccount разбирает изменения задач пользователя с курсора и кладёт события
// в очередь. Ошибка - только «Redmine недоступен»: по ней круг опроса обрывается.
func (s *Service) pollAccount(ctx context.Context, account *domain.Account) error {
	op := logger.NewLogOp(ctx, log, "PollAccount")

	// 1. Ключ: открыть и время от времени проверить
	key, err := s.sealer.Open(account.SealedKey, account.UserID)
	if err != nil {
		op.Error(err).Str("user_id", account.UserID).Msg("failed to open redmine api key")
		s.invalidate(ctx, account)
		return nil
	}
	account.APIKey = string(key)
	if s.now().Sub(account.VerifiedAt) >= keyCheckEvery {
		if err := s.verify(ctx, account); err != nil {
			return unavailable(err)
		}
	}

	// 2. Задачи на мне и задачи, которые я менял, изменённые в окне. Окно не старше
	// предела рассылки: старше всё равно не разошлём
	now := s.now()
	rid := strconv.FormatInt(account.RedmineUserID, 10)
	since := account.PollCursor.Add(-pollOverlap)
	if floor := now.Add(-notifyMaxAge); since.Before(floor) {
		since = floor
	}
	assigned, err := s.changedIssues(ctx, account, domain.IssueQuery{AssignedTo: rid}, since)
	if err != nil {
		err = s.redmineError(ctx, account, err)
		op.Warn().Err(err).Str("user_id", account.UserID).Msg("failed to poll assigned redmine issues")
		return unavailable(err)
	}
	touched, err := s.changedIssues(ctx, account, domain.IssueQuery{UpdatedBy: rid}, since)
	if err != nil {
		err = s.redmineError(ctx, account, err)
		op.Warn().Err(err).Str("user_id", account.UserID).Msg("failed to poll touched redmine issues")
		return unavailable(err)
	}

	// 3. События по журналам каждой задачи. Задача, журналы которой не прочитались,
	// пропускается и держит курсор: следующий прогон разберёт её снова
	w := watchContext{userID: account.UserID, me: account.RedmineUserID, since: since,
		reminderDelay: s.cfg.CommentReminderDelay}
	var events []domain.Notification
	var held time.Time
	seen := make(map[int64]bool)
	for _, issue := range append(assigned.issues, touched.issues...) {
		if seen[issue.ID] {
			continue
		}
		seen[issue.ID] = true
		if w.statuses == nil {
			w.statuses = s.statusNames(ctx, account.APIKey)
		}

		full, err := s.redmine.IssueJournals(ctx, account.APIKey, issue.ID)
		if errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrForbidden) {
			continue
		}
		if err != nil {
			if err = s.redmineError(ctx, account, err); errors.Is(err, domain.ErrNotLinked) || ctx.Err() != nil {
				return nil
			}
			op.Warn().Err(err).Str("user_id", account.UserID).Int64("issue_id", issue.ID).Msg("failed to read redmine issue journals")
			if held.IsZero() || issue.UpdatedOn.Before(held) {
				held = issue.UpdatedOn
			}
			continue
		}
		events = append(events, detectEvents(w, full)...)
	}

	// Срок, ставший сегодняшним после утреннего прохода (назначили, перенесли), -
	// по задачам на мне из того же окна, без лишних запросов
	for i := range assigned.issues {
		if event, ok := s.dueEvent(account, &assigned.issues[i], now); ok {
			events = append(events, event)
		}
	}

	added, err := s.notifications.Add(ctx, events)
	if err != nil {
		op.Warn().Err(err).Str("user_id", account.UserID).Msg("failed to queue redmine notifications")
		return nil
	}

	// 4. Курсор - по часам Redmine, но не дальше непрочитанной задачи и места, где
	// упёрлись в предел страниц: следующее окно начнётся там
	cursor := assigned.serverTime
	for _, page := range []changedPage{assigned, touched} {
		if resume := page.resumeAt(since).Add(pollOverlap); page.capped && resume.Before(cursor) {
			cursor = resume
		}
	}
	if !held.IsZero() && held.Before(cursor) {
		cursor = held
	}
	if err := s.accounts.AdvanceCursor(ctx, account.UserID, cursor); err != nil {
		op.Warn().Err(err).Str("user_id", account.UserID).Msg("failed to advance redmine cursor")
		return nil
	}

	if added > 0 {
		op.Info().Str("user_id", account.UserID).Int("events", added).Msg("redmine events queued")
	}

	// 5. Сроки: раз в день колледжа
	s.dueReminders(ctx, account)

	return nil
}

// unavailable оставляет только «Redmine недоступен»: прочее касается одного аккаунта.
func unavailable(err error) error {
	if errors.Is(err, domain.ErrUnavailable) {
		return err
	}
	return nil
}

// changedPage - задачи, изменённые в окне, по одному фильтру.
type changedPage struct {
	issues      []domain.Issue
	serverTime  time.Time // Часы Redmine на первом ответе
	capped      bool      // Упёрлись в предел страниц
	lastUpdated time.Time // updated_on последней прочитанной задачи
}

// resumeAt - откуда читать после упора в предел страниц. Если все прочитанные задачи
// изменены в начале окна (массовая правка), окно сдвигается на секунду, иначе встало бы.
func (p changedPage) resumeAt(since time.Time) time.Time {
	if p.lastUpdated.After(since) {
		return p.lastUpdated
	}
	return since.Add(time.Second)
}

// changedIssues читает задачи, изменённые с since, по возрастанию updated_on. Страницы -
// от updated_on последней задачи: со смещением задача, изменённая между ними, потерялась бы.
func (s *Service) changedIssues(ctx context.Context, account *domain.Account, q domain.IssueQuery,
	since time.Time) (changedPage, error) {
	q.Status = "*"
	q.SortAsc = true
	q.Limit = maxPageLimit
	q.UpdatedSince = since

	var page changedPage
	seen := make(map[int64]bool)
	for n := 0; n < maxIssuePages; n++ {
		res, err := s.redmine.Issues(ctx, account.APIKey, q)
		if err != nil {
			return changedPage{}, err
		}
		if n == 0 {
			page.serverTime = res.ServerTime
		}

		for _, issue := range res.Issues {
			if !seen[issue.ID] {
				seen[issue.ID] = true
				page.issues = append(page.issues, issue)
			}
			page.lastUpdated = issue.UpdatedOn
		}
		if len(res.Issues) < q.Limit {
			return page, nil
		}

		// Сотня задач с одним updated_on не сдвинула бы окно - тогда смещение
		if last := res.Issues[len(res.Issues)-1].UpdatedOn; last.After(q.UpdatedSince) {
			q.UpdatedSince, q.Offset = last, 0
		} else {
			q.Offset += q.Limit
		}
	}

	page.capped = true

	return page, nil
}

// sleep ждёт паузу или отмену контекста. false - контекст отменён.
func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}

	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
