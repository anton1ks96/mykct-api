package service

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/pkg/collegetime"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

// Области списка задач.
const (
	// ScopeAssigned - задачи на мне и на моих группах.
	ScopeAssigned = "assigned"
	// ScopeCreated - созданные мной.
	ScopeCreated = "created"
	// ScopeAll - все видимые мне.
	ScopeAll = "all"
)

// Фильтры статуса списка задач.
const (
	// StatusOpen - открытые (в Redmine колледжа «Done» тоже открыт).
	StatusOpen = "open"
	// StatusClosed - закрытые.
	StatusClosed = "closed"
	// StatusAll - все.
	StatusAll = "all"
)

// Страница списка по умолчанию и предел.
const (
	defaultPageLimit = 25
	maxPageLimit     = 100
)

// statusesTTL - сколько держать имена статусов: их правит только администратор Redmine.
const statusesTTL = time.Hour

// recheckEvery - как часто перепроверять ключ после ответа, похожего на анонимный.
const recheckEvery = time.Minute

// statusesRetry - через сколько повторить загрузку статусов после неудачи.
const statusesRetry = time.Minute

// Issues возвращает страницу задач пользователя.
func (s *Service) Issues(ctx context.Context, userID string, in ListIssuesInput) (*IssueList, error) {
	op := logger.NewLogOp(ctx, log, "Issues")
	ctx, cancel := s.requestContext(ctx)
	defer cancel()

	account, err := s.activeAccount(ctx, userID)
	if err != nil {
		logFailure(op, err, "failed to list redmine issues")
		return nil, err
	}

	query := domain.IssueQuery{ProjectID: in.ProjectID, Offset: max(in.Offset, 0), Limit: in.Limit}
	if query.Limit < 1 || query.Limit > maxPageLimit {
		query.Limit = defaultPageLimit
	}
	switch in.Scope {
	case ScopeCreated:
		query.Author = "me"
	case ScopeAll:
	default:
		query.AssignedTo = "me"
	}
	switch in.Status {
	case StatusClosed:
		query.Status = "closed"
	case StatusAll:
		query.Status = "*"
	default:
		query.Status = "open"
	}

	page, err := s.redmine.Issues(ctx, account.APIKey, query)
	if err != nil {
		// 404 и 403 на списке - про проект из фильтра: его нет или он закрыт
		err = s.notFoundError(ctx, account, err, domain.ErrProjectNotFound)
		logFailure(op, err, "failed to list redmine issues")
		return nil, err
	}

	// Пустой список бывает и от сброшенного ключа: Redmine молча считает его анонимом
	if len(page.Issues) == 0 {
		if err := s.recheckKey(ctx, account); err != nil {
			logFailure(op, err, "failed to list redmine issues")
			return nil, err
		}
	}

	op.Debug().Str("user_id", userID).Int("issues", len(page.Issues)).Msg("redmine issues listed")

	for i := range page.Issues {
		page.Issues[i].Overdue = s.overdue(&page.Issues[i])
	}

	return &IssueList{
		Issues:  page.Issues,
		Total:   page.Total,
		HasMore: query.Offset+len(page.Issues) < page.Total,
	}, nil
}

// Issue возвращает карточку задачи с комментариями.
func (s *Service) Issue(ctx context.Context, userID string, id int64) (*IssueCard, error) {
	op := logger.NewLogOp(ctx, log, "Issue")
	ctx, cancel := s.requestContext(ctx)
	defer cancel()

	account, err := s.activeAccount(ctx, userID)
	if err != nil {
		logFailure(op, err, "failed to get redmine issue")
		return nil, err
	}

	card, err := s.issueCard(ctx, account, id)
	if err != nil {
		logFailure(op, err, "failed to get redmine issue")
		return nil, err
	}

	return card, nil
}

// issueCard читает задачу и собирает карточку.
func (s *Service) issueCard(ctx context.Context, account *domain.Account, id int64) (*IssueCard, error) {
	issue, err := s.redmine.Issue(ctx, account.APIKey, id)
	if err != nil {
		return nil, s.issueError(ctx, account, err)
	}

	issue.Overdue = s.overdue(issue)
	statuses := s.statusNames(ctx, account.APIKey)
	card := &IssueCard{Issue: issue, WebURL: s.cfg.URL + "/issues/" + strconv.FormatInt(issue.ID, 10)}
	for _, j := range issue.Journals {
		comment := Comment{ID: j.ID, User: j.User, Notes: j.Notes, Private: j.PrivateNotes, CreatedOn: j.CreatedOn}
		if d, ok := j.Detail("status_id"); ok {
			comment.StatusChanged = true
			comment.StatusFrom = statusName(statuses, d.OldValue)
			comment.StatusTo = statusName(statuses, d.NewValue)
		}
		if comment.Notes != "" || comment.StatusChanged {
			card.Comments = append(card.Comments, comment)
		}
	}

	return card, nil
}

// Projects возвращает проекты, где пользователь участник, по названию. Запрос
// заодно проверяет ключ.
func (s *Service) Projects(ctx context.Context, userID string) ([]domain.Ref, error) {
	op := logger.NewLogOp(ctx, log, "Projects")
	ctx, cancel := s.requestContext(ctx)
	defer cancel()

	account, err := s.openAccount(ctx, userID)
	if err != nil {
		logFailure(op, err, "failed to list redmine projects")
		return nil, err
	}

	user, _, err := s.redmine.CurrentUser(ctx, account.APIKey, true)
	if err != nil {
		err = s.redmineError(ctx, account, err)
		logFailure(op, err, "failed to list redmine projects")
		return nil, err
	}
	s.touch(ctx, account)

	seen := make(map[int64]bool, len(user.Memberships))
	projects := make([]domain.Ref, 0, len(user.Memberships))
	for _, m := range user.Memberships {
		if !seen[m.Project.ID] {
			seen[m.Project.ID] = true
			projects = append(projects, m.Project)
		}
	}
	slices.SortFunc(projects, func(a, b domain.Ref) int { return strings.Compare(a.Name, b.Name) })

	return projects, nil
}

// Project возвращает проект с трекерами и участниками для выбора исполнителя.
func (s *Service) Project(ctx context.Context, userID string, id int64) (*domain.Project, error) {
	op := logger.NewLogOp(ctx, log, "Project")
	ctx, cancel := s.requestContext(ctx)
	defer cancel()

	account, err := s.activeAccount(ctx, userID)
	if err != nil {
		logFailure(op, err, "failed to get redmine project")
		return nil, err
	}

	project, err := s.redmine.Project(ctx, account.APIKey, id)
	if err != nil {
		err = s.notFoundError(ctx, account, err, domain.ErrProjectNotFound)
		logFailure(op, err, "failed to get redmine project")
		return nil, err
	}
	slices.SortFunc(project.Members, func(a, b domain.Ref) int { return strings.Compare(a.Name, b.Name) })

	return project, nil
}

// overdue - срок задачи прошёл по времени колледжа, а статус не закрыт и не из
// тех, где срок уже не важен (REDMINE_DUE_SKIP_STATUS_IDS: «Review», «Done»).
func (s *Service) overdue(issue *domain.Issue) bool {
	return issue.DueDate != "" && issue.DueDate < collegetime.Today(s.now()) && !issue.Status.IsClosed &&
		!slices.Contains(s.cfg.DueSkipStatusIDs, issue.Status.ID)
}

// issueError переводит отказ Redmine по задаче: и 404, и 403 - «не найдена или
// недоступна», 401 выключает привязку.
func (s *Service) issueError(ctx context.Context, account *domain.Account, err error) error {
	return s.notFoundError(ctx, account, err, domain.ErrIssueNotFound)
}

// notFoundError переводит 404 и 403 Redmine в notFound. Сброшенный ключ Redmine
// считает анонимом и тоже отвечает 404 или 403, поэтому ключ сперва перепроверяется.
func (s *Service) notFoundError(ctx context.Context, account *domain.Account, err, notFound error) error {
	if !errors.Is(err, domain.ErrNotFound) && !errors.Is(err, domain.ErrForbidden) {
		return s.redmineError(ctx, account, err)
	}
	if err := s.recheckKey(ctx, account); err != nil {
		return err
	}
	return notFound
}

// recheckKey перепроверяет ключ после ответа, который мог дать аноним: пустой
// список, 404, 403. Наверх идёт только «не привязан»: удачный ответ не становится 503.
func (s *Service) recheckKey(ctx context.Context, account *domain.Account) error {
	if s.now().Sub(account.VerifiedAt) < recheckEvery {
		return nil
	}
	if err := s.verify(ctx, account); errors.Is(err, domain.ErrNotLinked) {
		return err
	}
	return nil
}

// statusCache - имена статусов по id, общие для всех пользователей. Карту после
// записи не меняют: читатели держат её без замка.
type statusCache struct {
	mu        sync.Mutex
	names     map[int64]string
	nextFetch time.Time // Не раньше - следующая загрузка; после неудачи - через statusesRetry
	loading   bool
}

// statusNames возвращает имена статусов. Загрузка одна на всех и идёт вне замка:
// пока она идёт или после неудачи, отдаются прежние имена (карточка покажет id).
func (s *Service) statusNames(ctx context.Context, apiKey string) map[int64]string {
	s.statuses.mu.Lock()
	names := s.statuses.names
	if s.statuses.loading || s.now().Before(s.statuses.nextFetch) {
		s.statuses.mu.Unlock()
		return names
	}
	s.statuses.loading = true
	s.statuses.mu.Unlock()

	statuses, err := s.redmine.Statuses(ctx, apiKey)

	s.statuses.mu.Lock()
	defer s.statuses.mu.Unlock()
	s.statuses.loading = false
	if err != nil {
		log.Warn().Err(err).Msg("failed to fetch redmine statuses")
		s.statuses.nextFetch = s.now().Add(statusesRetry)
		return s.statuses.names
	}

	names = make(map[int64]string, len(statuses))
	for _, st := range statuses {
		names[st.ID] = strings.TrimSpace(st.Name)
	}
	s.statuses.names = names
	s.statuses.nextFetch = s.now().Add(statusesTTL)

	return names
}

// statusName - имя статуса по id из журнала; неизвестный - «#id».
func statusName(names map[int64]string, raw string) string {
	if raw == "" {
		return ""
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err == nil {
		if name, ok := names[id]; ok {
			return name
		}
	}
	return "#" + raw
}
