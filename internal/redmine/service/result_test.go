package service

import (
	"context"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/pkg/collegetime"
)

func TestResultEvidence(t *testing.T) {
	for _, tc := range []struct {
		description, notes string
		want               bool
	}{
		{"https://example.org/a", "", true},
		{"", "Макет HTTP://example.org", true},
		{"", "Исправил форму. Добавил валидацию.", true},
		{"", "PR #42", true}, {"", "в коммите abc", true}, {"", "в ветке feature/login", true},
		{"", "готово. Сделано! Принимаю работу. Закрываю.", false},
		{"", "Изменил форму регистрации.", false},
		{"", "Как дела? Когда будет результат?", false},
		{"", "Обновила экран. Проверила.", true},
		{"Описание задачи. Есть детали.", "progress", false},
		{"", "", false},
	} {
		issue := myIssue(domain.Journal{Notes: tc.notes}, domain.Journal{Notes: "Готово"})
		issue.Description = tc.description
		if got := hasResult(issue); got != tc.want {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}

func TestDoneResultReminder(t *testing.T) {
	w := testWatch()
	issue := myIssue(domain.Journal{ID: 33, User: domain.Ref{ID: w.me}, CreatedOn: at(2), Details: []domain.JournalDetail{attr("status_id", "3", "5")}})
	issue.Status = domain.Status{ID: 5, Name: "Done"}
	events := detectEvents(w, issue)
	if len(events) != 1 || events[0].Kind != domain.EventMissingResult || events[0].UserID != w.userID {
		t.Fatalf("events: %+v", events)
	}
	issue.Journals[0].User = teacher
	issue.Journals[0].Notes = "Сделано"
	if got := detectEvents(w, issue); len(got) != 2 || got[0].Kind != domain.EventMissingResult {
		t.Fatalf("teacher transition: %+v", got)
	}
	svc, _, queue, _ := watchService(t, &redmineStub{journals: func(string, int64) (*domain.Issue, error) { return issue, nil }}, at(0))
	ctx := context.Background()
	queue.Add(ctx, events)
	issue.Description = "https://example.org/work"
	if len(detectEvents(w, issue)) != 1 || svc.sendDue(ctx) != 0 {
		t.Fatal("unexpected reminder after result")
	}
	issue.Description = ""
	issue.Journals[0].ID = 34
	queue.Add(ctx, detectEvents(w, issue)[:1])
	if svc.sendDue(ctx) != 1 || svc.sendDue(ctx) != 0 {
		t.Fatal("expected a single result reminder for the new transition")
	}
	issue.AssignedTo = nil
	if len(detectEvents(w, issue)) != 0 {
		t.Fatal("not assigned to me")
	}
}

func TestDeadlineDelivery(t *testing.T) {
	start := time.Date(2026, 11, 5, 0, 0, 0, 0, collegetime.TZ())
	for _, status := range []string{"Review", "Done", "Archive", "перенос", "другой исполнитель"} {
		t.Run(status, func(t *testing.T) {
			issue := myIssue()
			issue.CreatedOn = start.Add(-time.Hour)
			issue.DueDate = "2026-11-05"
			issue.Status = domain.Status{ID: 3, Name: "Review"}
			svc, accounts, queue, _ := watchService(t, &redmineStub{journals: func(string, int64) (*domain.Issue, error) { return issue, nil }}, at(0))
			account := accounts.accounts["i25s0001"]
			now := start
			svc.now = func() time.Time { return now }
			ctx := context.Background()
			events := dueEvents(&account, issue, start)
			if len(events) != 2 || !events[0].SendAt.Equal(start) || !events[1].SendAt.Equal(start.Add(22*time.Hour)) {
				t.Fatalf("schedule: %+v", events)
			}
			queue.Add(ctx, events)
			queue.Add(ctx, events)
			if svc.sendDue(ctx) != 1 || svc.sendDue(ctx) != 0 {
				t.Fatal("midnight delivery")
			}
			now = start.Add(22*time.Hour - time.Second)
			if svc.sendDue(ctx) != 0 {
				t.Fatal("early delivery")
			}
			switch status {
			case "перенос":
				issue.DueDate = "2026-11-06"
			case "другой исполнитель":
				issue.AssignedTo = &teacher
			default:
				issue.Status.Name = status
			}
			now = start.Add(22 * time.Hour)
			want := 0
			if status == "Review" {
				want = 1
			}
			if got := svc.sendDue(ctx); got != want || svc.sendDue(ctx) != 0 {
				t.Fatalf("sent %d, want %d", got, want)
			}
		})
	}
}
