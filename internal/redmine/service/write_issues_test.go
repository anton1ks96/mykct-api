package service

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
)

func ptr[T any](v T) *T { return &v }

// TestCreateIssue - тема обрезается, ответ - карточка созданной задачи.
func TestCreateIssue(t *testing.T) {
	var sent domain.NewIssue
	redmine := &redmineStub{
		statuses: testStatuses,
		create: func(_ string, in domain.NewIssue) (int64, error) {
			sent = in
			return 10001, nil
		},
		issue: func(_ string, id int64) (*domain.Issue, error) {
			return &domain.Issue{ID: id, Subject: "Сверстать главную"}, nil
		},
	}
	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)
	linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())

	card, err := svc.CreateIssue(context.Background(), "i25s0001", CreateIssueInput{
		ProjectID: 593, Subject: "  Сверстать главную ", AssignedToID: 479, DueDate: "2026-11-20",
	})
	if err != nil {
		t.Fatalf("CreateIssue() returned error: %v", err)
	}
	if sent.Subject != "Сверстать главную" || sent.ProjectID != 593 || sent.AssignedToID != 479 {
		t.Errorf("unexpected new issue %+v", sent)
	}
	if card.Issue.ID != 10001 {
		t.Errorf("card id = %d", card.Issue.ID)
	}
}

// TestCreateIssueSurvivesReadFailure - созданная задача не превращается в ошибку,
// если Redmine не ответил на перечитывание: иначе клиент создал бы вторую.
func TestCreateIssueSurvivesReadFailure(t *testing.T) {
	redmine := &redmineStub{create: func(string, domain.NewIssue) (int64, error) { return 10001, nil }}
	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)
	linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())

	card, err := svc.CreateIssue(context.Background(), "i25s0001", CreateIssueInput{ProjectID: 593, Subject: "Тема"})
	if err != nil || card.Issue.ID != 10001 || card.WebURL != "https://pm.example/issues/10001" {
		t.Errorf("CreateIssue() = %+v, %v", card, err)
	}
}

// TestCreateIssueErrors - отказ Redmine доходит текстами, неизвестный проект - «не найден».
func TestCreateIssueErrors(t *testing.T) {
	for _, tc := range []struct {
		redmineErr error
		want       error
	}{
		{&domain.ValidationError{Messages: []string{"Исполнитель имеет неверное значение"}}, nil},
		{domain.ErrNotFound, domain.ErrProjectNotFound},
		{domain.ErrForbidden, domain.ErrForbidden},
	} {
		redmine := &redmineStub{create: func(string, domain.NewIssue) (int64, error) { return 0, tc.redmineErr }}
		accounts := newAccountsStub()
		svc := newTestService(t, redmine, accounts)
		linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())

		_, err := svc.CreateIssue(context.Background(), "i25s0001", CreateIssueInput{ProjectID: 593, Subject: "Тема"})
		if tc.want == nil {
			var v *domain.ValidationError
			if !errors.As(err, &v) || v.Messages[0] != "Исполнитель имеет неверное значение" {
				t.Errorf("CreateIssue() error = %v, want Redmine validation", err)
			}
			continue
		}
		if !errors.Is(err, tc.want) {
			t.Errorf("CreateIssue() with %v error = %v, want %v", tc.redmineErr, err, tc.want)
		}
	}
}

// TestUpdateIssueNotApplied - поля, которые Redmine молча пропустил, перечислены;
// перевод строк в описании и снятый исполнитель не считаются расхождением.
func TestUpdateIssueNotApplied(t *testing.T) {
	for _, tc := range []struct {
		name  string
		in    UpdateIssueInput
		after domain.Issue
		want  []string
	}{
		{
			"всё применилось",
			UpdateIssueInput{StatusID: ptr(int64(3)), Description: ptr("строка 1\nстрока 2"), AssignedToID: ptr(int64(0)), Notes: " Готово "},
			domain.Issue{Status: domain.Status{ID: 3}, Description: "строка 1\r\nстрока 2",
				Journals: []domain.Journal{{User: domain.Ref{ID: 282}, Notes: "Готово"}}},
			[]string{},
		},
		{
			"workflow не пустил статус",
			UpdateIssueInput{StatusID: ptr(int64(5)), Notes: "Готово"},
			domain.Issue{Status: domain.Status{ID: 3}, Journals: []domain.Journal{{User: domain.Ref{ID: 282}, Notes: "Готово"}}},
			[]string{"status_id"},
		},
		{
			"нет права комментировать и менять исполнителя",
			UpdateIssueInput{AssignedToID: ptr(int64(479)), Notes: "Готово"},
			domain.Issue{AssignedTo: &domain.Ref{ID: 12}, Journals: []domain.Journal{{User: domain.Ref{ID: 12}, Notes: "Готово"}}},
			[]string{"assigned_to_id", "notes"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent domain.IssueUpdate
			redmine := &redmineStub{
				statuses: testStatuses,
				update: func(_ string, _ int64, in domain.IssueUpdate) error {
					sent = in
					return nil
				},
				issue: func(_ string, id int64) (*domain.Issue, error) {
					after := tc.after
					after.ID = id
					return &after, nil
				},
			}
			accounts := newAccountsStub()
			svc := newTestService(t, redmine, accounts)
			linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())

			result, err := svc.UpdateIssue(context.Background(), "i25s0001", 9962, tc.in)
			if err != nil {
				t.Fatalf("UpdateIssue() returned error: %v", err)
			}
			if !slices.Equal(result.NotApplied, tc.want) {
				t.Errorf("not applied = %v, want %v", result.NotApplied, tc.want)
			}
			if tc.in.Notes != "" && sent.Notes != "Готово" {
				t.Errorf("notes sent as %q", sent.Notes)
			}
		})
	}
}

// TestUpdateIssueErrors - пустое изменение не уходит в Redmine; 404 - «не найдена»,
// 403 - запрет, 401 - отвязка; сбой перечитывания - успех без карточки.
func TestUpdateIssueErrors(t *testing.T) {
	accounts := newAccountsStub()
	redmine := &redmineStub{}
	svc := newTestService(t, redmine, accounts)
	linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())

	if _, err := svc.UpdateIssue(context.Background(), "i25s0001", 1, UpdateIssueInput{Notes: "   "}); !errors.Is(err, domain.ErrNothingToUpdate) {
		t.Errorf("empty update error = %v, want ErrNothingToUpdate", err)
	}
	if len(redmine.calls) != 0 {
		t.Errorf("empty update reached Redmine: %v", redmine.calls)
	}

	for _, tc := range []struct {
		redmineErr error
		want       error
	}{
		{domain.ErrNotFound, domain.ErrIssueNotFound},
		{domain.ErrForbidden, domain.ErrForbidden},
		{domain.ErrUnauthorized, domain.ErrNotLinked},
	} {
		redmine := &redmineStub{update: func(string, int64, domain.IssueUpdate) error { return tc.redmineErr }}
		accounts := newAccountsStub()
		svc := newTestService(t, redmine, accounts)
		linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())

		if _, err := svc.UpdateIssue(context.Background(), "i25s0001", 1, UpdateIssueInput{Notes: "x"}); !errors.Is(err, tc.want) {
			t.Errorf("UpdateIssue() with %v error = %v, want %v", tc.redmineErr, err, tc.want)
		}
	}

	redmine = &redmineStub{update: func(string, int64, domain.IssueUpdate) error { return nil }}
	accounts = newAccountsStub()
	svc = newTestService(t, redmine, accounts)
	linkedAccount(t, svc, accounts, "i25s0001", fakeKey, time.Now())
	result, err := svc.UpdateIssue(context.Background(), "i25s0001", 1, UpdateIssueInput{Notes: "x"})
	if err != nil || result.Card != nil || result.NotApplied == nil {
		t.Errorf("UpdateIssue() without re-read = %+v, %v", result, err)
	}
}

// TestNotesCheckedAgainstLatest - выброшенный комментарий не прячется за старым
// таким же: сверяется только моя последняя запись.
func TestNotesCheckedAgainstLatest(t *testing.T) {
	me := domain.Ref{ID: 282}
	issue := &domain.Issue{Status: domain.Status{ID: 3}, Journals: []domain.Journal{
		{ID: 1, User: me, Notes: "Готово"},
		{ID: 2, User: me, Details: []domain.JournalDetail{{Property: "attr", Name: "status_id", OldValue: "1", NewValue: "3"}}},
	}}

	got := notApplied(issue, 282, domain.IssueUpdate{StatusID: ptr(int64(3)), Notes: "Готово"})
	if !slices.Equal(got, []string{"notes"}) {
		t.Errorf("not applied = %v, want [notes]", got)
	}
}
