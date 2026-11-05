// Package rest реализует клиент REST API Redmine колледжа.
package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/internal/redmine/repository"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

// Соответствие интерфейсу проверяется на этапе компиляции.
var _ repository.Redmine = (*Client)(nil)

var log = logger.ComponentLogger("redmine.rest")

const (
	// apiKeyHeader - заголовок ключа API: в query (?key=) ключ осел бы в логах прокси.
	apiKeyHeader = "X-Redmine-API-Key"
	// maxBodyBytes - предел тела ответа: карточка с длинной историей укладывается с запасом.
	maxBodyBytes = 8 << 20
	// pageLimit - предел страницы Redmine.
	pageLimit = 100
	// maxMemberPages - сколько страниц участников проекта читать.
	maxMemberPages = 5
	// maxConnsPerHost - соединений с Redmine: опрос занимает до 4, остальное - запросам пользователей.
	maxConnsPerHost = 16
	// maxErrorMessages и maxErrorRunes ограничивают тексты 422 в ответе клиенту.
	maxErrorMessages = 5
	maxErrorRunes    = 300
)

// whoPattern - фильтр «кто»: me или числовой id без ведущих нулей.
var whoPattern = regexp.MustCompile(`^(me|[1-9][0-9]{0,17})$`)

// Client ходит в REST API Redmine.
type Client struct {
	http    *http.Client
	baseURL string
}

// NewClient создаёт клиент. Сертификат Redmine проверяется, редиректы не выполняются:
// при переходе Go снимает только Authorization и Cookie, а X-Redmine-API-Key унёс бы.
func NewClient(cfg config.RedmineConfig) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxConnsPerHost = maxConnsPerHost

	return &Client{
		http: &http.Client{
			Timeout:   cfg.Timeout,
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		baseURL: cfg.URL,
	}
}

// credentials - чем подписан запрос: ключом API или паролем (только привязка).
type credentials struct {
	apiKey   string
	login    string
	password string
}

// apply ставит ключ или Basic-авторизацию.
func (c credentials) apply(req *http.Request) {
	if c.apiKey != "" {
		req.Header.Set(apiKeyHeader, c.apiKey)
		return
	}
	req.SetBasicAuth(c.login, c.password)
}

// CurrentUserByPassword входит паролем и возвращает пользователя с ключом API.
func (c *Client) CurrentUserByPassword(ctx context.Context, login, password string) (*domain.User, time.Time, error) {
	op := logger.NewLogOp(ctx, log, "CurrentUserByPassword")

	var body userResponse
	serverTime, err := c.do(ctx, http.MethodGet, "/users/current.json", nil,
		credentials{login: login, password: password}, nil, &body)
	if err != nil {
		op.Debug().Err(err).Str("user_id", login).Msg("redmine password sign-in failed")
		return nil, time.Time{}, err
	}

	op.Debug().Str("user_id", login).Int64("redmine_user_id", body.User.ID).Msg("redmine password sign-in succeeded")

	return body.User.toDomain(), serverTime, nil
}

// CurrentUser возвращает владельца ключа, с участием в проектах по запросу.
func (c *Client) CurrentUser(ctx context.Context, apiKey string, withMemberships bool) (*domain.User, time.Time, error) {
	op := logger.NewLogOp(ctx, log, "CurrentUser")

	query := url.Values{}
	if withMemberships {
		query.Set("include", "memberships")
	}

	var body userResponse
	serverTime, err := c.do(ctx, http.MethodGet, "/users/current.json", query, credentials{apiKey: apiKey}, nil, &body)
	if err != nil {
		op.Debug().Err(err).Msg("failed to fetch redmine current user")
		return nil, time.Time{}, err
	}

	op.Debug().Int64("redmine_user_id", body.User.ID).Msg("redmine current user fetched")

	return body.User.toDomain(), serverTime, nil
}

// Issues возвращает страницу задач. Фильтры собираются из проверенных значений,
// запрос клиента в Redmine не проксируется.
func (c *Client) Issues(ctx context.Context, apiKey string, q domain.IssueQuery) (*domain.IssuePage, error) {
	op := logger.NewLogOp(ctx, log, "Issues")

	query, err := issuesQuery(q)
	if err != nil {
		return nil, err
	}

	var body issuesResponse
	serverTime, err := c.do(ctx, http.MethodGet, "/issues.json", query, credentials{apiKey: apiKey}, nil, &body)
	if err != nil {
		op.Debug().Err(err).Msg("failed to fetch redmine issues")
		return nil, err
	}

	page := &domain.IssuePage{Issues: make([]domain.Issue, 0, len(body.Issues)), Total: body.TotalCount, ServerTime: serverTime}
	for i := range body.Issues {
		page.Issues = append(page.Issues, body.Issues[i].toDomain())
	}

	op.Debug().Int("issues", len(page.Issues)).Int("total", page.Total).Msg("redmine issues fetched")

	return page, nil
}

// Issue возвращает карточку задачи.
func (c *Client) Issue(ctx context.Context, apiKey string, id int64) (*domain.Issue, error) {
	return c.issue(ctx, "Issue", apiKey, id, "attachments,journals,allowed_statuses")
}

// IssueJournals возвращает задачу с журналами.
func (c *Client) IssueJournals(ctx context.Context, apiKey string, id int64) (*domain.Issue, error) {
	return c.issue(ctx, "IssueJournals", apiKey, id, "journals")
}

// issue читает задачу с заданными include.
func (c *Client) issue(ctx context.Context, method, apiKey string, id int64, include string) (*domain.Issue, error) {
	op := logger.NewLogOp(ctx, log, method)

	if id <= 0 {
		return nil, domain.ErrNotFound
	}

	var body issueResponse
	_, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/issues/%d.json", id), url.Values{"include": {include}},
		credentials{apiKey: apiKey}, nil, &body)
	if err != nil {
		op.Debug().Err(err).Int64("issue_id", id).Msg("failed to fetch redmine issue")
		return nil, err
	}

	issue := body.Issue.toDomain()
	op.Debug().Int64("issue_id", id).Int("journals", len(issue.Journals)).Msg("redmine issue fetched")

	return &issue, nil
}

// CreateIssue создаёт задачу и возвращает её id.
func (c *Client) CreateIssue(ctx context.Context, apiKey string, in domain.NewIssue) (int64, error) {
	op := logger.NewLogOp(ctx, log, "CreateIssue")

	fields := map[string]any{"project_id": in.ProjectID, "subject": in.Subject}
	if in.TrackerID > 0 {
		fields["tracker_id"] = in.TrackerID
	}
	if in.Description != "" {
		fields["description"] = in.Description
	}
	if in.AssignedToID > 0 {
		fields["assigned_to_id"] = in.AssignedToID
	}
	if in.DueDate != "" {
		fields["due_date"] = in.DueDate
	}

	var body issueResponse
	if _, err := c.do(ctx, http.MethodPost, "/issues.json", nil, credentials{apiKey: apiKey},
		map[string]any{"issue": fields}, &body); err != nil {
		op.Debug().Err(err).Int64("project_id", in.ProjectID).Msg("failed to create redmine issue")
		return 0, err
	}
	if body.Issue.ID <= 0 {
		return 0, fmt.Errorf("%w: created issue without id", domain.ErrUnavailable)
	}

	op.Completed().Int64("issue_id", body.Issue.ID).Int64("project_id", in.ProjectID).Msg("redmine issue created")

	return body.Issue.ID, nil
}

// UpdateIssue меняет задачу. Пустой исполнитель Redmine ждёт пустой строкой.
func (c *Client) UpdateIssue(ctx context.Context, apiKey string, id int64, in domain.IssueUpdate) error {
	op := logger.NewLogOp(ctx, log, "UpdateIssue")

	if id <= 0 {
		return domain.ErrNotFound
	}

	fields := map[string]any{}
	if in.StatusID != nil {
		fields["status_id"] = *in.StatusID
	}
	if in.Description != nil {
		fields["description"] = *in.Description
	}
	if in.AssignedToID != nil {
		if *in.AssignedToID > 0 {
			fields["assigned_to_id"] = *in.AssignedToID
		} else {
			fields["assigned_to_id"] = ""
		}
	}
	if in.Notes != "" {
		fields["notes"] = in.Notes
	}

	if _, err := c.do(ctx, http.MethodPut, fmt.Sprintf("/issues/%d.json", id), nil, credentials{apiKey: apiKey},
		map[string]any{"issue": fields}, nil); err != nil {
		op.Debug().Err(err).Int64("issue_id", id).Msg("failed to update redmine issue")
		return err
	}

	op.Completed().Int64("issue_id", id).Msg("redmine issue updated")

	return nil
}

// Project возвращает проект с трекерами и участниками. Группы пропускаются:
// исполнитель выбирается из людей.
func (c *Client) Project(ctx context.Context, apiKey string, id int64) (*domain.Project, error) {
	op := logger.NewLogOp(ctx, log, "Project")

	if id <= 0 {
		return nil, domain.ErrNotFound
	}

	var body projectResponse
	if _, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/projects/%d.json", id), url.Values{"include": {"trackers"}},
		credentials{apiKey: apiKey}, nil, &body); err != nil {
		op.Debug().Err(err).Int64("project_id", id).Msg("failed to fetch redmine project")
		return nil, err
	}

	project := &domain.Project{ID: body.Project.ID, Name: body.Project.Name}
	for _, t := range body.Project.Trackers {
		project.Trackers = append(project.Trackers, t.toDomain())
	}

	seen := make(map[int64]bool)
	for page := 0; page < maxMemberPages; page++ {
		var members membershipsResponse
		query := url.Values{"offset": {strconv.Itoa(page * pageLimit)}, "limit": {strconv.Itoa(pageLimit)}}
		if _, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/projects/%d/memberships.json", id), query,
			credentials{apiKey: apiKey}, nil, &members); err != nil {
			op.Debug().Err(err).Int64("project_id", id).Msg("failed to fetch redmine project members")
			return nil, err
		}

		for _, m := range members.Memberships {
			if m.User == nil || seen[m.User.ID] {
				continue
			}
			seen[m.User.ID] = true
			project.Members = append(project.Members, m.User.toDomain())
		}

		if len(members.Memberships) < pageLimit || (page+1)*pageLimit >= members.TotalCount {
			break
		}
	}

	op.Debug().Int64("project_id", id).Int("members", len(project.Members)).Msg("redmine project fetched")

	return project, nil
}

// Statuses возвращает все статусы задач.
func (c *Client) Statuses(ctx context.Context, apiKey string) ([]domain.Status, error) {
	op := logger.NewLogOp(ctx, log, "Statuses")

	var body statusesResponse
	if _, err := c.do(ctx, http.MethodGet, "/issue_statuses.json", nil, credentials{apiKey: apiKey}, nil, &body); err != nil {
		op.Debug().Err(err).Msg("failed to fetch redmine statuses")
		return nil, err
	}

	statuses := make([]domain.Status, 0, len(body.Statuses))
	for _, s := range body.Statuses {
		statuses = append(statuses, s.toDomain())
	}

	return statuses, nil
}

// issuesQuery собирает параметры списка задач и отбрасывает негодные фильтры.
func issuesQuery(q domain.IssueQuery) (url.Values, error) {
	query := url.Values{}

	for _, f := range []struct{ key, value string }{
		{"assigned_to_id", q.AssignedTo}, {"author_id", q.Author}, {"updated_by", q.UpdatedBy},
	} {
		if f.value == "" {
			continue
		}
		if !whoPattern.MatchString(f.value) {
			return nil, fmt.Errorf("invalid %s filter %q", f.key, f.value)
		}
		query.Set(f.key, f.value)
	}

	if q.ProjectID > 0 {
		query.Set("project_id", strconv.FormatInt(q.ProjectID, 10))
	}

	switch q.Status {
	case "":
		query.Set("status_id", "open")
	case "open", "closed", "*":
		query.Set("status_id", q.Status)
	default:
		return nil, fmt.Errorf("invalid status filter %q", q.Status)
	}

	if !q.UpdatedSince.IsZero() {
		query.Set("updated_on", ">="+q.UpdatedSince.UTC().Format(time.RFC3339))
	}
	if q.DueDate != "" {
		if _, err := time.Parse(time.DateOnly, q.DueDate); err != nil {
			return nil, fmt.Errorf("invalid due date filter %q", q.DueDate)
		}
		query.Set("due_date", q.DueDate)
	}

	// id вторым ключом: у задач с одним updated_on порядок между страницами не плывёт
	if q.SortAsc {
		query.Set("sort", "updated_on,id")
	} else {
		query.Set("sort", "updated_on:desc,id:desc")
	}

	limit := q.Limit
	if limit < 1 || limit > pageLimit {
		limit = pageLimit
	}
	query.Set("limit", strconv.Itoa(limit))
	query.Set("offset", strconv.Itoa(max(q.Offset, 0)))

	return query, nil
}

// do отправляет запрос и разбирает ответ в dst. Возвращает часы Redmine из
// заголовка Date, а без него - текущее время.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, creds credentials,
	payload, dst any) (time.Time, error) {
	var body io.Reader = http.NoBody
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return time.Time{}, fmt.Errorf("failed to marshal redmine request: %w", err)
		}
		body = bytes.NewReader(raw)
	}

	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to build redmine request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "ru")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	creds.apply(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %v", domain.ErrUnavailable, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: failed to read response: %v", domain.ErrUnavailable, err)
	}
	if len(raw) > maxBodyBytes {
		return time.Time{}, fmt.Errorf("%w: response over %d bytes", domain.ErrUnavailable, maxBodyBytes)
	}

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
		if dst != nil {
			if err := json.Unmarshal(raw, dst); err != nil {
				return time.Time{}, fmt.Errorf("%w: invalid JSON with status %d: %v", domain.ErrUnavailable, resp.StatusCode, err)
			}
		}
		return serverTime(resp.Header), nil
	case http.StatusNoContent:
		return serverTime(resp.Header), nil
	case http.StatusUnauthorized:
		return time.Time{}, domain.ErrUnauthorized
	case http.StatusForbidden:
		return time.Time{}, domain.ErrForbidden
	case http.StatusNotFound:
		return time.Time{}, domain.ErrNotFound
	case http.StatusUnprocessableEntity:
		return time.Time{}, validationError(raw)
	default:
		return time.Time{}, fmt.Errorf("%w: unexpected status %d", domain.ErrUnavailable, resp.StatusCode)
	}
}

// serverTime читает часы Redmine из заголовка Date.
func serverTime(h http.Header) time.Time {
	if t, err := http.ParseTime(h.Get("Date")); err == nil {
		return t.UTC()
	}
	return time.Now().UTC()
}

// validationError разбирает ответ 422 {"errors": [...]} с ограничением на объём.
func validationError(raw []byte) error {
	var body struct {
		Errors []string `json:"errors"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || len(body.Errors) == 0 {
		return &domain.ValidationError{Messages: []string{"Redmine отклонил данные"}}
	}

	messages := make([]string, 0, min(len(body.Errors), maxErrorMessages))
	for _, msg := range body.Errors[:min(len(body.Errors), maxErrorMessages)] {
		if utf8.RuneCountInString(msg) > maxErrorRunes {
			msg = string([]rune(msg)[:maxErrorRunes]) + "…"
		}
		messages = append(messages, msg)
	}

	return &domain.ValidationError{Messages: messages}
}
