package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
)

// testStatuses - статусы Redmine колледжа.
func testStatuses(string) ([]domain.Status, error) {
	return []domain.Status{{ID: 1, Name: "ToDo"}, {ID: 3, Name: "Review"}, {ID: 4, Name: "Correction"},
		{ID: 8, Name: " Frozen"}, {ID: 6, Name: "Archive", IsClosed: true}}, nil
}

// TestIssuesQueryMapping - область и статус списка превращаются в фильтры Redmine.
func TestIssuesQueryMapping(t *testing.T) {
	for _, tc := range []struct {
		in   ListIssuesInput
		want domain.IssueQuery
	}{
		{ListIssuesInput{}, domain.IssueQuery{AssignedTo: "me", Status: "open", Limit: 25}},
		{ListIssuesInput{Scope: ScopeCreated, Status: StatusClosed, Limit: 100, Offset: 50},
			domain.IssueQuery{Author: "me", Status: "closed", Limit: 100, Offset: 50}},
		{ListIssuesInput{Scope: ScopeAll, Status: StatusAll, ProjectID: 593, Limit: 1000, Offset: -5},
			domain.IssueQuery{ProjectID: 593, Status: "*", Limit: 25}},
	} {
		var got domain.IssueQuery
		redmine := &redmineStub{issues: func(_ string, q domain.IssueQuery) (*domain.IssuePage, error) {
			got = q
			return &domain.IssuePage{Issues: make([]domain.Issue, 2), Total: q.Offset + 3}, nil
		}}
		accounts := newAccountsStub()
		svc := newTestService(t, redmine, accounts)
		linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())

		list, err := svc.Issues(context.Background(), "i25s0001", tc.in)
		if err != nil {
			t.Fatalf("Issues(%+v) returned error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("Issues(%+v) query = %+v, want %+v", tc.in, got, tc.want)
		}
		if !list.HasMore {
			t.Errorf("Issues(%+v) has_more = false with one more issue left", tc.in)
		}
	}
}

// TestIssueCardComments - в карточку идут записи с текстом или сменой статуса,
// имена статусов подставляются из кэша.
func TestIssueCardComments(t *testing.T) {
	at := time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	redmine := &redmineStub{
		statuses: testStatuses,
		issue: func(_ string, id int64) (*domain.Issue, error) {
			return &domain.Issue{ID: id, Journals: []domain.Journal{
				{ID: 1, Notes: "Только текст", CreatedOn: at},
				{ID: 2, Details: []domain.JournalDetail{{Property: "attr", Name: "status_id", OldValue: "1", NewValue: "3"}}},
				{ID: 3, Notes: "Поправьте", PrivateNotes: true,
					Details: []domain.JournalDetail{{Property: "attr", Name: "status_id", OldValue: "3", NewValue: "9"}}},
				{ID: 4, Details: []domain.JournalDetail{{Property: "attr", Name: "due_date", OldValue: "", NewValue: "2026-11-20"}}},
			}}, nil
		},
	}
	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)
	linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())

	card, err := svc.Issue(context.Background(), "i25s0001", 9962)
	if err != nil {
		t.Fatalf("Issue() returned error: %v", err)
	}
	if card.WebURL != "https://pm.example/issues/9962" || len(card.Comments) != 3 {
		t.Fatalf("unexpected card: url %s, %d comments", card.WebURL, len(card.Comments))
	}
	if c := card.Comments[0]; c.StatusChanged || c.Notes != "Только текст" || !c.CreatedOn.Equal(at) {
		t.Errorf("unexpected text comment %+v", c)
	}
	if c := card.Comments[1]; !c.StatusChanged || c.StatusFrom != "ToDo" || c.StatusTo != "Review" {
		t.Errorf("unexpected status comment %+v", c)
	}
	if c := card.Comments[2]; !c.Private || c.StatusFrom != "Review" || c.StatusTo != "#9" {
		t.Errorf("unexpected private comment %+v", c)
	}

	if _, err := svc.Issue(context.Background(), "i25s0001", 9962); err != nil {
		t.Fatalf("second Issue() returned error: %v", err)
	}
	if redmine.count("statuses") != 1 {
		t.Errorf("statuses fetched %d times, want once", redmine.count("statuses"))
	}
}

// TestIssueErrors - 404 и 403 - «не найдена», 401 выключает привязку.
func TestIssueErrors(t *testing.T) {
	for _, tc := range []struct {
		redmineErr error
		want       error
		invalid    bool
	}{
		{domain.ErrNotFound, domain.ErrIssueNotFound, false},
		{domain.ErrForbidden, domain.ErrIssueNotFound, false},
		{domain.ErrUnauthorized, domain.ErrNotLinked, true},
		{domain.ErrUnavailable, domain.ErrUnavailable, false},
	} {
		redmine := &redmineStub{issue: func(string, int64) (*domain.Issue, error) { return nil, tc.redmineErr }}
		accounts := newAccountsStub()
		svc := newTestService(t, redmine, accounts)
		linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())

		if _, err := svc.Issue(context.Background(), "i25s0001", 1); !errors.Is(err, tc.want) {
			t.Errorf("Issue() with %v error = %v, want %v", tc.redmineErr, err, tc.want)
		}
		if got := accounts.accounts["i25s0001"].State == domain.AccountInvalid; got != tc.invalid {
			t.Errorf("Issue() with %v invalidated = %v, want %v", tc.redmineErr, got, tc.invalid)
		}
	}
}

// TestIssuesNotLinked - без привязки Redmine не трогается.
func TestIssuesNotLinked(t *testing.T) {
	redmine := &redmineStub{}
	svc := newTestService(t, redmine, newAccountsStub())

	if _, err := svc.Issues(context.Background(), "i25s0001", ListIssuesInput{}); !errors.Is(err, domain.ErrNotLinked) {
		t.Errorf("Issues() error = %v, want ErrNotLinked", err)
	}
	if len(redmine.calls) != 0 {
		t.Errorf("Redmine was called: %v", redmine.calls)
	}
}

// TestProjects - проекты из участия без повторов и по названию; ключ проверен заодно.
func TestProjects(t *testing.T) {
	redmine := &redmineStub{current: func(_ string, withMemberships bool) (*domain.User, time.Time, error) {
		if !withMemberships {
			t.Error("memberships were not requested")
		}
		return &domain.User{ID: 282, Memberships: []domain.Membership{
			{Project: domain.Ref{ID: 2, Name: "Яблоко"}},
			{Project: domain.Ref{ID: 1, Name: "Арбуз"}},
			{Project: domain.Ref{ID: 2, Name: "Яблоко"}},
		}}, redmineTime, nil
	}}
	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)
	linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now().Add(-time.Hour))

	projects, err := svc.Projects(context.Background(), "i25s0001")
	if err != nil {
		t.Fatalf("Projects() returned error: %v", err)
	}
	if len(projects) != 2 || projects[0].Name != "Арбуз" || projects[1].Name != "Яблоко" {
		t.Errorf("unexpected projects %+v", projects)
	}
	if redmine.count("current") != 1 || time.Since(accounts.accounts["i25s0001"].VerifiedAt) > time.Minute {
		t.Errorf("projects request did not double as the key check: %d calls", redmine.count("current"))
	}
}

// TestProjectMembersSorted - участники по имени, закрытый проект - «не найден».
func TestProjectMembersSorted(t *testing.T) {
	redmine := &redmineStub{project: func(_ string, id int64) (*domain.Project, error) {
		if id == 7 {
			return nil, domain.ErrForbidden
		}
		return &domain.Project{ID: id, Members: []domain.Ref{{ID: 2, Name: "Петрова Анна"}, {ID: 1, Name: "Иванов Иван"}}}, nil
	}}
	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)
	linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())

	project, err := svc.Project(context.Background(), "i25s0001", 593)
	if err != nil {
		t.Fatalf("Project() returned error: %v", err)
	}
	if project.Members[0].Name != "Иванов Иван" {
		t.Errorf("members are not sorted: %+v", project.Members)
	}
	if _, err := svc.Project(context.Background(), "i25s0001", 7); !errors.Is(err, domain.ErrProjectNotFound) {
		t.Errorf("Project() of a closed project error = %v, want ErrProjectNotFound", err)
	}
}

// TestIssuesOverdue - просрочка по дню колледжа, без закрытых и статусов, где
// срок уже не важен.
func TestIssuesOverdue(t *testing.T) {
	// 20:00 UTC 5 ноября - уже 6 ноября в колледже
	now := time.Date(2026, 11, 5, 20, 0, 0, 0, time.UTC)
	redmine := &redmineStub{issues: func(string, domain.IssueQuery) (*domain.IssuePage, error) {
		return &domain.IssuePage{Issues: []domain.Issue{
			{ID: 1, DueDate: "2026-11-05", Status: domain.Status{ID: 2}},
			{ID: 2, DueDate: "2026-11-06", Status: domain.Status{ID: 2}},
			{ID: 3, DueDate: "2026-11-01", Status: domain.Status{ID: 3}},
			{ID: 4, DueDate: "2026-11-01", Status: domain.Status{ID: 6, IsClosed: true}},
			{ID: 5, Status: domain.Status{ID: 2}},
		}, Total: 5}, nil
	}}
	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)
	linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())
	svc.now = func() time.Time { return now }
	account := accounts.accounts["i25s0001"]
	account.VerifiedAt = now
	accounts.accounts["i25s0001"] = account

	list, err := svc.Issues(context.Background(), "i25s0001", ListIssuesInput{Status: StatusAll})
	if err != nil {
		t.Fatalf("Issues() returned error: %v", err)
	}
	for _, issue := range list.Issues {
		if want := issue.ID == 1; issue.Overdue != want {
			t.Errorf("issue %d overdue = %v, want %v", issue.ID, issue.Overdue, want)
		}
	}
}
