package rest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
)

// testKey - заведомо ненастоящий ключ API.
const testKey = "0123456789abcdef0123456789abcdef01234567"

// serverDate - часы подставного Redmine в заголовке Date.
var serverDate = time.Date(2026, 11, 5, 11, 25, 57, 0, time.UTC)

// newTestClient поднимает подставной Redmine и клиент к нему.
func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return NewClient(config.RedmineConfig{URL: srv.URL, Timeout: 5 * time.Second})
}

// respondFile отвечает фикстурой из testdata как Redmine.
func respondFile(t *testing.T, w http.ResponseWriter, status int, name string) {
	t.Helper()

	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("failed to read fixture: %v", err)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Date", serverDate.Format(http.TimeFormat))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// checkKey проверяет, что запрос подписан ключом API, а не паролем.
func checkKey(t *testing.T, r *http.Request) {
	t.Helper()

	if got := r.Header.Get(apiKeyHeader); got != testKey {
		t.Errorf("API key header = %q", got)
	}
	if r.Header.Get("Authorization") != "" {
		t.Error("request with API key also carries Authorization")
	}
	if r.URL.Query().Get("key") != "" {
		t.Error("API key leaked into the query")
	}
	if r.Header.Get("Accept-Language") != "ru" {
		t.Errorf("Accept-Language = %q", r.Header.Get("Accept-Language"))
	}
}

// TestCurrentUserByPassword - привязка идёт Basic-авторизацией, ключ и часы Redmine
// берутся из ответа.
func TestCurrentUserByPassword(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		login, password, ok := r.BasicAuth()
		if !ok || login != "i25s0001" || password != "secret1" {
			t.Errorf("basic auth = %q %q %v", login, password, ok)
		}
		if r.Header.Get(apiKeyHeader) != "" {
			t.Error("password sign-in carries an API key")
		}
		if r.Method != http.MethodGet || r.URL.Path != "/users/current.json" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		respondFile(t, w, http.StatusOK, "user_current.json")
	})

	user, now, err := client.CurrentUserByPassword(context.Background(), "i25s0001", "secret1")
	if err != nil {
		t.Fatalf("CurrentUserByPassword() returned error: %v", err)
	}
	if user.ID != 282 || user.Login != "i25s0001" || user.Name != "Иванов Иван" || user.APIKey != testKey {
		t.Errorf("unexpected user %+v", user)
	}
	if !now.Equal(serverDate) {
		t.Errorf("server time = %v, want %v", now, serverDate)
	}
}

// TestCurrentUserMemberships - проверка ключа с участием в проектах.
func TestCurrentUserMemberships(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkKey(t, r)
		if r.URL.Query().Get("include") != "memberships" {
			t.Errorf("include = %q", r.URL.Query().Get("include"))
		}
		respondFile(t, w, http.StatusOK, "user_current.json")
	})

	user, _, err := client.CurrentUser(context.Background(), testKey, true)
	if err != nil {
		t.Fatalf("CurrentUser() returned error: %v", err)
	}
	if len(user.Memberships) != 2 || user.Memberships[1].Project.Name != "Командный проект" ||
		len(user.Memberships[1].Roles) != 2 {
		t.Errorf("unexpected memberships %+v", user.Memberships)
	}
}

// TestIssuesQuery - фильтры уходят в Redmine как есть, страница разбирается вместе с null.
func TestIssuesQuery(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkKey(t, r)
		q := r.URL.Query()
		want := map[string]string{
			"assigned_to_id": "me",
			"updated_by":     "282",
			"project_id":     "593",
			"status_id":      "*",
			"updated_on":     ">=2026-11-05T10:00:00Z",
			"due_date":       "2026-11-06",
			"sort":           "updated_on,id",
			"offset":         "20",
			"limit":          "100",
		}
		for key, value := range want {
			if q.Get(key) != value {
				t.Errorf("query %s = %q, want %q", key, q.Get(key), value)
			}
		}
		if q.Has("author_id") {
			t.Error("empty author filter was sent")
		}
		respondFile(t, w, http.StatusOK, "issues.json")
	})

	page, err := client.Issues(context.Background(), testKey, domain.IssueQuery{
		AssignedTo:   "me",
		UpdatedBy:    "282",
		ProjectID:    593,
		Status:       "*",
		UpdatedSince: time.Date(2026, 11, 5, 15, 0, 0, 0, time.FixedZone("YEKT", 5*3600)),
		DueDate:      "2026-11-06",
		SortAsc:      true,
		Offset:       20,
		Limit:        500,
	})
	if err != nil {
		t.Fatalf("Issues() returned error: %v", err)
	}
	if page.Total != 42 || len(page.Issues) != 2 || !page.ServerTime.Equal(serverDate) {
		t.Fatalf("unexpected page: total %d, issues %d, time %v", page.Total, len(page.Issues), page.ServerTime)
	}

	first, second := page.Issues[0], page.Issues[1]
	if first.AssignedToID() != 479 || first.DueDate != "2026-10-31" || first.Status.Name != "Review" ||
		!first.UpdatedOn.Equal(time.Date(2026, 11, 5, 5, 17, 50, 0, time.UTC)) {
		t.Errorf("unexpected first issue %+v", first)
	}
	if second.AssignedTo != nil || second.DueDate != "" || second.StartDate != "" || second.Description != "" {
		t.Errorf("null fields of the second issue are not empty: %+v", second)
	}
}

// TestIssuesRejectsInjection - негодный фильтр не уходит в Redmine вовсе.
func TestIssuesRejectsInjection(t *testing.T) {
	var called atomic.Bool
	client := newTestClient(t, func(http.ResponseWriter, *http.Request) { called.Store(true) })

	for _, q := range []domain.IssueQuery{
		{AssignedTo: "1&key=other"},
		{Author: "me "},
		{UpdatedBy: "01"},
		{Status: "open&status_id=*"},
		{DueDate: "2026-13-01"},
	} {
		if _, err := client.Issues(context.Background(), testKey, q); err == nil {
			t.Errorf("Issues(%+v) accepted an invalid filter", q)
		}
	}
	if called.Load() {
		t.Error("invalid filter reached Redmine")
	}
}

// TestIssueCard - карточка с журналами, вложениями и разрешёнными статусами.
func TestIssueCard(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkKey(t, r)
		if r.URL.Path != "/issues/9962.json" || r.URL.Query().Get("include") != "attachments,journals,allowed_statuses" {
			t.Errorf("unexpected request %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		respondFile(t, w, http.StatusOK, "issue.json")
	})

	issue, err := client.Issue(context.Background(), testKey, 9962)
	if err != nil {
		t.Fatalf("Issue() returned error: %v", err)
	}
	if len(issue.Journals) != 4 || len(issue.Attachments) != 1 || len(issue.AllowedStatuses) != 3 {
		t.Fatalf("unexpected card: %d journals, %d attachments, %d statuses",
			len(issue.Journals), len(issue.Attachments), len(issue.AllowedStatuses))
	}

	assign := issue.Journals[2]
	detail, ok := assign.Detail("assigned_to_id")
	if !ok || detail.OldValue != "" || detail.NewValue != "479" || !assign.ChangesFields() {
		t.Errorf("unexpected assignment journal %+v", assign)
	}
	if !issue.Journals[3].PrivateNotes || issue.Journals[3].ChangesFields() {
		t.Errorf("unexpected private note journal %+v", issue.Journals[3])
	}
	if a := issue.Attachments[0]; a.Filename != "report.pdf" || a.Filesize != 12345 || a.Author.ID != 479 {
		t.Errorf("unexpected attachment %+v", a)
	}
}

// TestCreateIssue - в теле только заданные поля, id берётся из ответа 201.
func TestCreateIssue(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkKey(t, r)
		if r.Method != http.MethodPost || r.URL.Path != "/issues.json" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var body map[string]map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("failed to decode body: %v", err)
		}
		issue := body["issue"]
		if issue["project_id"] != float64(593) || issue["subject"] != "Сверстать главную" ||
			issue["due_date"] != "2026-11-20" {
			t.Errorf("unexpected body %v", issue)
		}
		for _, absent := range []string{"tracker_id", "description", "assigned_to_id"} {
			if _, ok := issue[absent]; ok {
				t.Errorf("empty field %s was sent", absent)
			}
		}
		respondFile(t, w, http.StatusCreated, "issue.json")
	})

	id, err := client.CreateIssue(context.Background(), testKey, domain.NewIssue{
		ProjectID: 593, Subject: "Сверстать главную", DueDate: "2026-11-20",
	})
	if err != nil {
		t.Fatalf("CreateIssue() returned error: %v", err)
	}
	if id != 9962 {
		t.Errorf("CreateIssue() = %d, want 9962", id)
	}
}

// TestUpdateIssue - снятие исполнителя уходит пустой строкой, 204 - успех.
func TestUpdateIssue(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkKey(t, r)
		if r.Method != http.MethodPut || r.URL.Path != "/issues/9962.json" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		want := `{"issue":{"assigned_to_id":"","notes":"Готово","status_id":3}}`
		if string(raw) != want {
			t.Errorf("body = %s, want %s", raw, want)
		}
		w.WriteHeader(http.StatusNoContent)
	})

	status, unassign := int64(3), int64(0)
	err := client.UpdateIssue(context.Background(), testKey, 9962, domain.IssueUpdate{
		StatusID: &status, AssignedToID: &unassign, Notes: "Готово",
	})
	if err != nil {
		t.Fatalf("UpdateIssue() returned error: %v", err)
	}
}

// TestProjectMembers - участники читаются по страницам, группы и повторы пропускаются.
func TestProjectMembers(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkKey(t, r)
		switch r.URL.Path {
		case "/projects/593.json":
			respondFile(t, w, http.StatusOK, "project.json")
		case "/projects/593/memberships.json":
			offset := r.URL.Query().Get("offset")
			var rows []string
			if offset == "0" {
				for i := 1; i <= pageLimit; i++ {
					rows = append(rows, fmt.Sprintf(`{"id":%d,"project":{"id":593,"name":"П"},"user":{"id":%d,"name":"Участник %d"},"roles":[]}`, i, i, i))
				}
				rows[1] = `{"id":2,"project":{"id":593,"name":"П"},"group":{"id":900,"name":"Группа"},"roles":[]}`
			} else {
				rows = []string{
					`{"id":201,"project":{"id":593,"name":"П"},"user":{"id":1,"name":"Участник 1"},"roles":[]}`,
					`{"id":202,"project":{"id":593,"name":"П"},"user":{"id":500,"name":"Последний"},"roles":[]}`,
				}
			}
			fmt.Fprintf(w, `{"memberships":[%s],"total_count":102,"offset":%s,"limit":100}`, strings.Join(rows, ","), offset)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	})

	project, err := client.Project(context.Background(), testKey, 593)
	if err != nil {
		t.Fatalf("Project() returned error: %v", err)
	}
	if len(project.Trackers) != 2 || project.Name != "Учебный проект" {
		t.Errorf("unexpected project %+v", project)
	}
	// 100 строк первой страницы минус группа, со второй - только новый участник
	if len(project.Members) != 100 || project.Members[len(project.Members)-1].ID != 500 {
		t.Errorf("members = %d, last %+v", len(project.Members), project.Members[len(project.Members)-1])
	}
	for _, m := range project.Members {
		if m.ID == 900 {
			t.Error("group got into members")
		}
	}
}

// TestStatusMapping - ответы Redmine превращаются в ошибки модуля.
func TestStatusMapping(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		want    error
	}{
		{"401", status(http.StatusUnauthorized, ""), domain.ErrUnauthorized},
		{"403", status(http.StatusForbidden, ""), domain.ErrForbidden},
		{"404", status(http.StatusNotFound, ""), domain.ErrNotFound},
		{"500", status(http.StatusInternalServerError, "oops"), domain.ErrUnavailable},
		{"HTML вместо JSON", status(http.StatusOK, "<html>Maintenance</html>"), domain.ErrUnavailable},
		{"слишком большой ответ", status(http.StatusOK, `{"issue":"`+strings.Repeat("x", maxBodyBytes)+`"}`), domain.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newTestClient(t, tc.handler)
			if _, err := client.Issue(context.Background(), testKey, 1); !errors.Is(err, tc.want) {
				t.Errorf("Issue() error = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestValidationError - тексты 422 доходят до сервиса, но в пределах.
func TestValidationError(t *testing.T) {
	long := strings.Repeat("я", maxErrorRunes+50)
	client := newTestClient(t, status(http.StatusUnprocessableEntity,
		`{"errors":["Исполнитель имеет неверное значение","`+long+`","3","4","5","6"]}`))

	err := client.UpdateIssue(context.Background(), testKey, 1, domain.IssueUpdate{Notes: "x"})
	var v *domain.ValidationError
	if !errors.As(err, &v) {
		t.Fatalf("UpdateIssue() error = %v, want ValidationError", err)
	}
	if len(v.Messages) != maxErrorMessages || v.Messages[0] != "Исполнитель имеет неверное значение" ||
		len([]rune(v.Messages[1])) != maxErrorRunes+1 {
		t.Errorf("unexpected messages %q", v.Messages)
	}
}

// TestRedirectKeepsKey - редирект не выполняется: ключ не уходит на чужой хост.
func TestRedirectKeepsKey(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.Header.Get(apiKeyHeader) != "" {
			leaked.Store(true)
		}
	}))
	defer other.Close()

	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
	})

	if _, err := client.Issue(context.Background(), testKey, 1); !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("Issue() error = %v, want ErrUnavailable", err)
	}
	if leaked.Load() {
		t.Error("API key followed the redirect")
	}
}

// TestUnreachable - недоступный Redmine - ErrUnavailable.
func TestUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	client := NewClient(config.RedmineConfig{URL: srv.URL, Timeout: time.Second})

	if _, _, err := client.CurrentUser(context.Background(), testKey, false); !errors.Is(err, domain.ErrUnavailable) {
		t.Errorf("CurrentUser() error = %v, want ErrUnavailable", err)
	}
}

// status отвечает кодом и телом.
func status(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}

// TestJournalsAscending - пользователю с «комментариями в обратном порядке» Redmine
// отдаёт историю от новых к старым; в модуле она всегда по возрастанию.
func TestJournalsAscending(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"issue":{"id":1,"journals":[
			{"id":30,"user":{"id":1,"name":"А"},"notes":"третья","created_on":"2026-11-05T12:00:00Z","details":[]},
			{"id":20,"user":{"id":1,"name":"А"},"notes":"вторая","created_on":"2026-11-05T11:00:00Z","details":[]},
			{"id":10,"user":{"id":1,"name":"А"},"notes":"первая","created_on":"2026-11-05T11:00:00Z","details":[]}]}}`)
	})

	issue, err := client.IssueJournals(context.Background(), testKey, 1)
	if err != nil {
		t.Fatalf("IssueJournals() returned error: %v", err)
	}
	var ids []int64
	for _, j := range issue.Journals {
		ids = append(ids, j.ID)
	}
	if fmt.Sprint(ids) != "[10 20 30]" {
		t.Errorf("journal order = %v, want [10 20 30]", ids)
	}
}
