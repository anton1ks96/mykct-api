package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/pkg/collegetime"
)

// at - время относительно начала окна опроса.
var windowStart = time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)

func at(minutes int) time.Time { return windowStart.Add(time.Duration(minutes) * time.Minute) }

// testNow - часы сервиса в тестах опроса: через полчаса после начала окна.
var testNow = at(30)

// testWatch - разбор для пользователя 282 с окном от windowStart.
func testWatch() watchContext {
	return watchContext{userID: "i25s0001", me: 282, since: windowStart,
		statuses: map[int64]string{1: "ToDo", 3: "Review", 4: "Correction"}}
}

// attr - изменение поля в журнале.
func attr(name, from, to string) domain.JournalDetail {
	return domain.JournalDetail{Property: "attr", Name: name, OldValue: from, NewValue: to}
}

// myIssue - задача на пользователе 282, созданная до окна им самим.
func myIssue(journals ...domain.Journal) *domain.Issue {
	return &domain.Issue{ID: 9962, Subject: "Сверстать главную", Author: domain.Ref{ID: 282},
		AssignedTo: &domain.Ref{ID: 282}, CreatedOn: at(-60), Journals: journals}
}

var teacher = domain.Ref{ID: 12, Name: "Петрова Анна"}

// TestDetectEvents - какие изменения задачи становятся push.
func TestDetectEvents(t *testing.T) {
	for _, tc := range []struct {
		name  string
		issue *domain.Issue
		keys  []string
		kinds []string
		body  string
	}{
		{"чужая задача", &domain.Issue{ID: 1, AssignedTo: &domain.Ref{ID: 7}, Author: teacher, CreatedOn: at(1)}, nil, nil, ""},
		{"на группе", &domain.Issue{ID: 1, AssignedTo: &domain.Ref{ID: 900}, Author: teacher, CreatedOn: at(1)}, nil, nil, ""},
		{"создана другим сразу на меня",
			&domain.Issue{ID: 1, Subject: "Новая", AssignedTo: &domain.Ref{ID: 282}, Author: teacher, CreatedOn: at(1)},
			[]string{"a:c:1"}, []string{domain.EventAssigned}, "Петрова Анна: новая задача на вас"},
		{"создана мной на себя",
			&domain.Issue{ID: 1, AssignedTo: &domain.Ref{ID: 282}, Author: domain.Ref{ID: 282}, CreatedOn: at(1)}, nil, nil, ""},
		{"создана до окна",
			&domain.Issue{ID: 1, AssignedTo: &domain.Ref{ID: 282}, Author: teacher, CreatedOn: at(-1)}, nil, nil, ""},
		{"переназначена на меня",
			myIssue(domain.Journal{ID: 5, User: teacher, CreatedOn: at(2), Details: []domain.JournalDetail{attr("assigned_to_id", "7", "282")}}),
			[]string{"a:j:5"}, []string{domain.EventAssigned}, "Петрова Анна: задача назначена на вас"},
		{"туда и обратно - одно событие",
			myIssue(
				domain.Journal{ID: 5, User: teacher, CreatedOn: at(2), Details: []domain.JournalDetail{attr("assigned_to_id", "7", "282")}},
				domain.Journal{ID: 6, User: teacher, CreatedOn: at(3), Details: []domain.JournalDetail{attr("assigned_to_id", "282", "7")}},
				domain.Journal{ID: 7, User: teacher, CreatedOn: at(4), Details: []domain.JournalDetail{attr("assigned_to_id", "7", "282")}},
			),
			[]string{"a:j:7"}, []string{domain.EventAssigned}, ""},
		{"создана на меня, потом переназначена - без события о создании",
			&domain.Issue{ID: 1, AssignedTo: &domain.Ref{ID: 282}, Author: teacher, CreatedOn: at(1), Journals: []domain.Journal{
				{ID: 8, User: teacher, CreatedOn: at(2), Details: []domain.JournalDetail{attr("assigned_to_id", "7", "282")}}}},
			[]string{"a:j:8"}, []string{domain.EventAssigned}, ""},
		{"комментарий преподавателя",
			myIssue(domain.Journal{ID: 9, User: teacher, Notes: "Поправьте\nотступы", CreatedOn: at(5)}),
			[]string{"j:9"}, []string{domain.EventComment}, "Петрова Анна: Поправьте отступы"},
		{"смена статуса",
			myIssue(domain.Journal{ID: 10, User: teacher, CreatedOn: at(5), Details: []domain.JournalDetail{attr("status_id", "3", "4")}}),
			[]string{"j:10"}, []string{domain.EventStatus}, "Петрова Анна: статус «Review» → «Correction»"},
		{"статус и комментарий",
			myIssue(domain.Journal{ID: 11, User: teacher, Notes: "Есть замечания", CreatedOn: at(5),
				Details: []domain.JournalDetail{attr("status_id", "3", "4")}}),
			[]string{"j:11"}, []string{domain.EventComment}, "Петрова Анна: статус «Review» → «Correction». Есть замечания"},
		{"назначение с комментарием - одно событие",
			myIssue(domain.Journal{ID: 12, User: teacher, Notes: "Возьмите", CreatedOn: at(5),
				Details: []domain.JournalDetail{attr("assigned_to_id", "", "282")}}),
			[]string{"a:j:12"}, []string{domain.EventAssigned}, ""},
		{"свой комментарий и чужое до окна",
			myIssue(
				domain.Journal{ID: 13, User: domain.Ref{ID: 282}, Notes: "Готово", CreatedOn: at(5)},
				domain.Journal{ID: 14, User: teacher, Notes: "Старое", CreatedOn: at(-5)},
			), nil, nil, ""},
		{"чужое изменение срока", myIssue(domain.Journal{ID: 15, User: teacher, CreatedOn: at(5),
			Details: []domain.JournalDetail{attr("due_date", "", "2026-11-20")}}), nil, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := detectEvents(testWatch(), tc.issue)

			var keys, kinds []string
			for _, e := range events {
				keys = append(keys, e.Key)
				kinds = append(kinds, e.Kind)
				if e.UserID != "i25s0001" || e.IssueID != tc.issue.ID || !e.SendAt.Equal(e.OccurredAt) ||
					!e.ExpiresAt.After(e.OccurredAt) || !strings.HasPrefix(e.Title, "#") {
					t.Errorf("malformed event %+v", e)
				}
			}
			if !slices.Equal(keys, tc.keys) || !slices.Equal(kinds, tc.kinds) {
				t.Fatalf("events = %v %v, want %v %v", keys, kinds, tc.keys, tc.kinds)
			}
			if tc.body != "" && events[0].Body != tc.body {
				t.Errorf("body = %q, want %q", events[0].Body, tc.body)
			}
		})
	}
}

// watchService - сервис с привязкой i25s0001 (Redmine id 282) и курсором cursor.
func watchService(t *testing.T, redmine *redmineStub, cursor time.Time) (*Service, *accountsStub, *notificationsStub, *notifierStub) {
	t.Helper()

	accounts := newAccountsStub()
	svc := newTestService(t, redmine, accounts)
	// Часы сервиса - внутри тестового окна: окно «не старше 12 часов» не уедет с датой
	svc.now = func() time.Time { return testNow }
	linkedAccount(t, svc, accounts, "i25s0001", fakeKey, testNow)
	// Сроки за сегодня уже собраны: их проверяют отдельные тесты
	account := accounts.accounts["i25s0001"]
	account.PollCursor = cursor
	account.DueCheckedOn = collegetime.Today(testNow)
	accounts.accounts["i25s0001"] = account

	notifications := newNotificationsStub()
	notifier := &notifierStub{}
	svc.notifications = notifications
	svc.notifier = notifier
	if redmine.statuses == nil {
		redmine.statuses = testStatuses
	}

	return svc, accounts, notifications, notifier
}

// TestPollAccount - окно с запасом назад, фильтры по числовому id, события в
// очередь, курсор - по часам Redmine.
func TestPollAccount(t *testing.T) {
	cursor := at(0)
	serverNow := at(7)
	var queries []domain.IssueQuery
	redmine := &redmineStub{
		issues: func(_ string, q domain.IssueQuery) (*domain.IssuePage, error) {
			queries = append(queries, q)
			if q.AssignedTo != "" {
				return &domain.IssuePage{Issues: []domain.Issue{{ID: 9962, UpdatedOn: at(5)}}, Total: 1, ServerTime: serverNow}, nil
			}
			return &domain.IssuePage{Issues: []domain.Issue{{ID: 9962, UpdatedOn: at(5)}, {ID: 77, UpdatedOn: at(6)}},
				Total: 2, ServerTime: serverNow}, nil
		},
		journals: func(_ string, id int64) (*domain.Issue, error) {
			if id == 77 {
				return nil, domain.ErrForbidden
			}
			return myIssue(domain.Journal{ID: 9, User: teacher, Notes: "Поправьте", CreatedOn: at(5)}), nil
		},
	}
	svc, accounts, notifications, _ := watchService(t, redmine, cursor)

	account := accounts.accounts["i25s0001"]
	svc.pollAccount(context.Background(), &account)

	if len(queries) != 2 || queries[0].AssignedTo != "282" || queries[1].UpdatedBy != "282" {
		t.Fatalf("unexpected queries %+v", queries)
	}
	for _, q := range queries {
		if q.Status != "*" || !q.SortAsc || !q.UpdatedSince.Equal(cursor.Add(-pollOverlap)) || q.Limit != 100 {
			t.Errorf("unexpected query %+v", q)
		}
	}
	if redmine.count("journals") != 2 {
		t.Errorf("journals fetched %d times, want once per issue", redmine.count("journals"))
	}
	if keys := notifications.keys(); !slices.Equal(keys, []string{"j:9"}) {
		t.Errorf("queued %v, want [j:9]", keys)
	}
	if got := accounts.accounts["i25s0001"].PollCursor; !got.Equal(serverNow) {
		t.Errorf("cursor = %v, want Redmine time %v", got, serverNow)
	}
}

// TestPollAccountFailureKeepsCursor - сбой второго запроса не сдвигает курсор и
// ничего не кладёт в очередь: следующий прогон разберёт окно заново.
func TestPollAccountFailureKeepsCursor(t *testing.T) {
	cursor := at(0)
	redmine := &redmineStub{
		issues: func(_ string, q domain.IssueQuery) (*domain.IssuePage, error) {
			if q.UpdatedBy != "" {
				return nil, domain.ErrUnavailable
			}
			return &domain.IssuePage{Issues: []domain.Issue{{ID: 9962, UpdatedOn: at(5)}}, ServerTime: at(7)}, nil
		},
		journals: func(string, int64) (*domain.Issue, error) {
			return myIssue(domain.Journal{ID: 9, User: teacher, Notes: "Поправьте", CreatedOn: at(5)}), nil
		},
	}
	svc, accounts, notifications, _ := watchService(t, redmine, cursor)

	account := accounts.accounts["i25s0001"]
	svc.pollAccount(context.Background(), &account)

	if got := accounts.accounts["i25s0001"].PollCursor; !got.Equal(cursor) {
		t.Errorf("cursor moved to %v after a failed poll", got)
	}
	if len(notifications.keys()) != 0 {
		t.Errorf("failed poll queued %v", notifications.keys())
	}
}

// TestChangedIssuesPaging - следующая страница - от updated_on последней задачи;
// при упоре в предел страниц курсор встаёт на последнюю разобранную.
func TestChangedIssuesPaging(t *testing.T) {
	var queries []domain.IssueQuery
	page := func(from int) []domain.Issue {
		issues := make([]domain.Issue, maxPageLimit)
		for i := range issues {
			issues[i] = domain.Issue{ID: int64(from + i), UpdatedOn: at(from + i)}
		}
		return issues
	}
	redmine := &redmineStub{
		issues: func(_ string, q domain.IssueQuery) (*domain.IssuePage, error) {
			queries = append(queries, q)
			if q.UpdatedBy != "" {
				return &domain.IssuePage{ServerTime: at(10000)}, nil
			}
			return &domain.IssuePage{Issues: page(len(queries) * 100), ServerTime: at(10000)}, nil
		},
		journals: func(_ string, id int64) (*domain.Issue, error) { return &domain.Issue{ID: id}, nil },
	}
	svc, accounts, _, _ := watchService(t, redmine, at(0))

	account := accounts.accounts["i25s0001"]
	svc.pollAccount(context.Background(), &account)

	if len(queries) != maxIssuePages+1 {
		t.Fatalf("queries = %d, want %d pages and the second filter", len(queries), maxIssuePages)
	}
	if !queries[1].UpdatedSince.Equal(at(199)) || queries[1].Offset != 0 {
		t.Errorf("second page = %+v, want keyset from the last updated_on", queries[1])
	}
	// Следующее окно начнётся ровно с последней разобранной задачи
	if got := accounts.accounts["i25s0001"].PollCursor.Add(-pollOverlap); !got.Equal(at(599)) {
		t.Errorf("next window from %v, want the last processed %v", got, at(599))
	}
}

// TestSendDue - событие уходит один раз, с данными для перехода к задаче.
func TestSendDue(t *testing.T) {
	svc, _, notifications, notifier := watchService(t, &redmineStub{}, at(0))
	now := testNow
	if _, err := notifications.Add(context.Background(), []domain.Notification{
		{UserID: "i25s0001", Key: "j:9", Kind: domain.EventComment, IssueID: 9962, Title: "#9962 Сверстать главную",
			Body: "Петрова Анна: Поправьте", OccurredAt: now, SendAt: now},
		{UserID: "i25s0001", Key: "j:1", Kind: domain.EventComment, IssueID: 1, OccurredAt: now.Add(-13 * time.Hour),
			SendAt: now.Add(-13 * time.Hour)},
	}); err != nil {
		t.Fatalf("Add() returned error: %v", err)
	}

	for range 2 {
		svc.sendDue(context.Background())
	}

	if len(notifier.sent) != 1 {
		t.Fatalf("sent %d pushes, want 1 (the stale one is dropped, the fresh one is not repeated)", len(notifier.sent))
	}
	msg := notifier.sent[0]
	if msg.Title != "#9962 Сверстать главную" || msg.Body != "Петрова Анна: Поправьте" || msg.Thread != "redmine:9962" ||
		msg.Channel != "redmine" || msg.Data["type"] != "redmine_issue" || msg.Data["issue_id"] != "9962" ||
		msg.Data["event"] != domain.EventComment || !slices.Equal(notifier.to[0], []string{"i25s0001"}) {
		t.Errorf("unexpected push %+v to %v", msg, notifier.to[0])
	}
}

// TestWatchOnce - опрашиваются только активные студенты, повтор окна не задваивает push.
func TestWatchOnce(t *testing.T) {
	redmine := &redmineStub{
		issues: func(key string, q domain.IssueQuery) (*domain.IssuePage, error) {
			if q.UpdatedBy != "" {
				return &domain.IssuePage{ServerTime: testNow}, nil
			}
			return &domain.IssuePage{Issues: []domain.Issue{{ID: 9962, UpdatedOn: at(29)}}, ServerTime: testNow}, nil
		},
		journals: func(string, int64) (*domain.Issue, error) {
			issue := myIssue(domain.Journal{ID: 9, User: teacher, Notes: "Поправьте", CreatedOn: at(29)})
			return issue, nil
		},
	}
	svc, accounts, _, notifier := watchService(t, redmine, at(0))
	linkedAccount(t, svc, accounts, "i25s0002", fakeKey, testNow)

	for range 2 {
		svc.watchOnce(context.Background())
	}

	if redmine.count("journals") != 2 {
		t.Errorf("journals fetched %d times, want once per run for the active student only", redmine.count("journals"))
	}
	if len(notifier.sent) != 1 {
		t.Errorf("sent %d pushes, want 1", len(notifier.sent))
	}
}

// TestReminderEvents - напоминание о комментарии: моё изменение полей без текста,
// в любой задаче, с отложенной отправкой.
func TestReminderEvents(t *testing.T) {
	w := testWatch()
	w.reminderDelay = 15 * time.Minute
	me := domain.Ref{ID: 282}

	for _, tc := range []struct {
		name  string
		issue *domain.Issue
		keys  []string
	}{
		{"смена статуса без комментария", myIssue(domain.Journal{ID: 20, User: me, CreatedOn: at(3),
			Details: []domain.JournalDetail{attr("status_id", "1", "3")}}), []string{"c:20"}},
		{"с комментарием", myIssue(domain.Journal{ID: 21, User: me, Notes: "Готово", CreatedOn: at(3),
			Details: []domain.JournalDetail{attr("status_id", "1", "3")}}), nil},
		{"только связь", myIssue(domain.Journal{ID: 22, User: me, CreatedOn: at(3),
			Details: []domain.JournalDetail{{Property: "relation", Name: "relates", NewValue: "1"}}}), nil},
		{"чужая задача", &domain.Issue{ID: 5, AssignedTo: &domain.Ref{ID: 7}, Author: teacher, Journals: []domain.Journal{
			{ID: 23, User: me, CreatedOn: at(3), Details: []domain.JournalDetail{attr("description", "a", "b")}}}}, []string{"c:23"}},
		{"до окна", myIssue(domain.Journal{ID: 24, User: me, CreatedOn: at(-3),
			Details: []domain.JournalDetail{attr("status_id", "1", "3")}}), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := detectEvents(w, tc.issue)
			var keys []string
			for _, e := range events {
				keys = append(keys, e.Key)
				if e.Kind != domain.EventCommentReminder || e.JournalID == 0 ||
					!e.SendAt.Equal(e.OccurredAt.Add(15*time.Minute)) {
					t.Errorf("malformed reminder %+v", e)
				}
			}
			if !slices.Equal(keys, tc.keys) {
				t.Errorf("reminders = %v, want %v", keys, tc.keys)
			}
		})
	}
}

// TestReminderSendCheck - в момент отправки напоминание уходит, только если
// изменение осталось моей последней записью; недоступный Redmine откладывает решение.
func TestReminderSendCheck(t *testing.T) {
	me := domain.Ref{ID: 282}
	change := domain.Journal{ID: 30, User: me, CreatedOn: testNow.Add(-20 * time.Minute),
		Details: []domain.JournalDetail{attr("status_id", "1", "3")}}
	comment := domain.Journal{ID: 31, User: me, Notes: "Готово", CreatedOn: testNow.Add(-10 * time.Minute)}
	teacherNote := domain.Journal{ID: 32, User: teacher, Notes: "Ок", CreatedOn: testNow.Add(-5 * time.Minute)}

	for _, tc := range []struct {
		name     string
		journals func(string, int64) (*domain.Issue, error)
		sent     int
		pending  bool // осталось к отправке
	}{
		{"не прокомментировал", func(string, int64) (*domain.Issue, error) { return myIssue(change, teacherNote), nil }, 1, false},
		{"прокомментировал позже", func(string, int64) (*domain.Issue, error) { return myIssue(change, comment), nil }, 0, false},
		{"задачу закрыли от меня", func(string, int64) (*domain.Issue, error) { return nil, domain.ErrForbidden }, 0, false},
		{"Redmine не отвечает", func(string, int64) (*domain.Issue, error) { return nil, domain.ErrUnavailable }, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, notifications, notifier := watchService(t, &redmineStub{journals: tc.journals}, at(0))
			now := testNow
			reminder := domain.Notification{UserID: "i25s0001", Key: "c:30", Kind: domain.EventCommentReminder,
				IssueID: 9962, JournalID: 30, OccurredAt: now.Add(-20 * time.Minute), SendAt: now.Add(-5 * time.Minute)}
			if _, err := notifications.Add(context.Background(), []domain.Notification{reminder}); err != nil {
				t.Fatalf("Add() returned error: %v", err)
			}

			svc.sendDue(context.Background())

			if len(notifier.sent) != tc.sent {
				t.Errorf("sent %d pushes, want %d", len(notifier.sent), tc.sent)
			}
			due, _ := notifications.Due(context.Background(), now, now.Add(-time.Hour), 10)
			if (len(due) == 1) != tc.pending {
				t.Errorf("pending = %v, want %v", len(due) == 1, tc.pending)
			}
		})
	}
}

// TestDueReminders - раз в день колледжа после часа напоминания: задачи на мне
// со сроком сегодня, кроме статусов без напоминания.
func TestDueReminders(t *testing.T) {
	yekt := collegetime.TZ()
	for _, tc := range []struct {
		name    string
		now     time.Time
		checked string
		day     string // ожидаемый день запроса; пусто - запроса нет
	}{
		{"до часа напоминания", time.Date(2026, 11, 5, 8, 59, 0, 0, yekt), "", ""},
		{"после часа", time.Date(2026, 11, 5, 9, 0, 0, 0, yekt), "2026-11-04", "2026-11-05"},
		{"уже собрано сегодня", time.Date(2026, 11, 5, 15, 0, 0, 0, yekt), "2026-11-05", ""},
		// 19:30 UTC - уже следующий день колледжа
		{"полночь по колледжу", time.Date(2026, 11, 5, 19, 30, 0, 0, time.UTC), "2026-11-05", "2026-11-06"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var queries []domain.IssueQuery
			redmine := &redmineStub{issues: func(_ string, q domain.IssueQuery) (*domain.IssuePage, error) {
				queries = append(queries, q)
				me := &domain.Ref{ID: 282}
				return &domain.IssuePage{Issues: []domain.Issue{
					{ID: 1, Subject: "Отчёт", Status: domain.Status{ID: 2}, DueDate: q.DueDate, AssignedTo: me},
					{ID: 2, Subject: "На проверке", Status: domain.Status{ID: 3}, DueDate: q.DueDate, AssignedTo: me},
				}}, nil
			}}
			svc, accounts, notifications, _ := watchService(t, redmine, at(0))
			svc.now = func() time.Time { return tc.now }
			if tc.name == "полночь по колледжу" {
				svc.cfg.DueReminderHour = 0
			}
			account := accounts.accounts["i25s0001"]
			account.DueCheckedOn = tc.checked

			svc.dueReminders(context.Background(), &account)

			if tc.day == "" {
				if len(queries) != 0 {
					t.Errorf("due query sent: %+v", queries)
				}
				return
			}
			if len(queries) != 1 || queries[0].AssignedTo != "282" || queries[0].Status != "open" || queries[0].DueDate != tc.day {
				t.Fatalf("unexpected due queries %+v", queries)
			}
			if keys := notifications.keys(); !slices.Equal(keys, []string{"d:1:" + tc.day}) {
				t.Errorf("queued %v, want only the issue outside skip statuses", keys)
			}
			if accounts.accounts["i25s0001"].DueCheckedOn != tc.day {
				t.Errorf("due day is not marked: %q", accounts.accounts["i25s0001"].DueCheckedOn)
			}
		})
	}
}

// TestPollAccountDueToday - срок, ставший сегодняшним после утреннего прохода
// (назначили, перенесли), ловится опросом изменений тем же ключом.
func TestPollAccountDueToday(t *testing.T) {
	now := time.Date(2026, 11, 5, 14, 0, 0, 0, collegetime.TZ())
	me := &domain.Ref{ID: 282}
	redmine := &redmineStub{
		issues: func(_ string, q domain.IssueQuery) (*domain.IssuePage, error) {
			if q.AssignedTo == "" {
				return &domain.IssuePage{ServerTime: now}, nil
			}
			return &domain.IssuePage{Issues: []domain.Issue{
				{ID: 1, Subject: "Перенесли на сегодня", DueDate: "2026-11-05", Status: domain.Status{ID: 2}, AssignedTo: me},
				{ID: 2, Subject: "На проверке", DueDate: "2026-11-05", Status: domain.Status{ID: 3}, AssignedTo: me},
				{ID: 3, Subject: "Завтра", DueDate: "2026-11-06", Status: domain.Status{ID: 2}, AssignedTo: me},
			}, ServerTime: now}, nil
		},
		journals: func(_ string, id int64) (*domain.Issue, error) { return &domain.Issue{ID: id, AssignedTo: me}, nil },
	}
	svc, accounts, notifications, _ := watchService(t, redmine, now.Add(-time.Hour))
	svc.now = func() time.Time { return now }
	account := accounts.accounts["i25s0001"]
	account.DueCheckedOn = "2026-11-05"

	svc.pollAccount(context.Background(), &account)

	if keys := notifications.keys(); !slices.Equal(keys, []string{"d:1:2026-11-05"}) {
		t.Errorf("queued %v, want only the open issue due today", keys)
	}
}

// TestPollAccountSkipsBrokenIssue - задача, журналы которой не читаются, не мешает
// событиям остальных и держит курсор, чтобы следующий прогон разобрал её снова.
func TestPollAccountSkipsBrokenIssue(t *testing.T) {
	redmine := &redmineStub{
		issues: func(_ string, q domain.IssueQuery) (*domain.IssuePage, error) {
			if q.UpdatedBy != "" {
				return &domain.IssuePage{ServerTime: at(20)}, nil
			}
			return &domain.IssuePage{Issues: []domain.Issue{{ID: 13, UpdatedOn: at(3)}, {ID: 9962, UpdatedOn: at(5)}},
				ServerTime: at(20)}, nil
		},
		journals: func(_ string, id int64) (*domain.Issue, error) {
			if id == 13 {
				return nil, domain.ErrUnavailable
			}
			return myIssue(domain.Journal{ID: 9, User: teacher, Notes: "Поправьте", CreatedOn: at(5)}), nil
		},
	}
	svc, accounts, notifications, _ := watchService(t, redmine, at(0))

	account := accounts.accounts["i25s0001"]
	if err := svc.pollAccount(context.Background(), &account); err != nil {
		t.Fatalf("pollAccount() = %v, one broken issue is not an outage", err)
	}

	if keys := notifications.keys(); !slices.Equal(keys, []string{"j:9"}) {
		t.Errorf("queued %v, want the other issue's event", keys)
	}
	if got := accounts.accounts["i25s0001"].PollCursor; !got.Equal(at(3)) {
		t.Errorf("cursor = %v, want held at the broken issue %v", got, at(3))
	}
}

// TestPollWindowFloor - задача, которая не читается дольше предела рассылки,
// выпадает из окна и больше не держит курсор.
func TestPollWindowFloor(t *testing.T) {
	var since time.Time
	redmine := &redmineStub{issues: func(_ string, q domain.IssueQuery) (*domain.IssuePage, error) {
		since = q.UpdatedSince
		return &domain.IssuePage{ServerTime: testNow}, nil
	}}
	svc, accounts, _, _ := watchService(t, redmine, testNow.Add(-20*time.Hour))

	account := accounts.accounts["i25s0001"]
	if err := svc.pollAccount(context.Background(), &account); err != nil {
		t.Fatalf("pollAccount() returned error: %v", err)
	}
	if !since.Equal(testNow.Add(-notifyMaxAge)) {
		t.Errorf("window from %v, want not older than %v", since, testNow.Add(-notifyMaxAge))
	}
}

// TestChangedIssuesMassUpdate - больше страниц задач с одним updated_on (массовая
// правка) не держат курсор на месте вечно.
func TestChangedIssuesMassUpdate(t *testing.T) {
	var sinces []time.Time
	redmine := &redmineStub{
		issues: func(_ string, q domain.IssueQuery) (*domain.IssuePage, error) {
			if q.UpdatedBy != "" {
				return &domain.IssuePage{ServerTime: at(20)}, nil
			}
			sinces = append(sinces, q.UpdatedSince)
			issues := make([]domain.Issue, maxPageLimit)
			for i := range issues {
				issues[i] = domain.Issue{ID: int64(q.Offset + i + 1), UpdatedOn: at(-5)}
			}
			return &domain.IssuePage{Issues: issues, ServerTime: at(20)}, nil
		},
		journals: func(_ string, id int64) (*domain.Issue, error) { return &domain.Issue{ID: id}, nil },
	}
	svc, accounts, _, _ := watchService(t, redmine, at(0))

	account := accounts.accounts["i25s0001"]
	if err := svc.pollAccount(context.Background(), &account); err != nil {
		t.Fatalf("pollAccount() returned error: %v", err)
	}
	next := accounts.accounts["i25s0001"].PollCursor.Add(-pollOverlap)
	if !next.After(sinces[0]) {
		t.Errorf("next window from %v, stuck at %v", next, sinces[0])
	}
}

// TestWatchOnceCutsShort - недоступный Redmine обрывает круг после нескольких
// опросов подряд, а не ждёт таймаута на каждом аккаунте.
func TestWatchOnceCutsShort(t *testing.T) {
	redmine := &redmineStub{issues: func(string, domain.IssueQuery) (*domain.IssuePage, error) {
		return nil, domain.ErrUnavailable
	}}
	svc, accounts, _, _ := watchService(t, redmine, at(0))
	students := studentsStub{}
	for i := range 40 {
		id := fmt.Sprintf("i25s%04d", i)
		linkedAccount(t, svc, accounts, id, fakeKey, testNow)
		students = append(students, id)
	}
	svc.students = students

	svc.watchOnce(context.Background())

	if polled := redmine.count("issues"); polled > pollFailureLimit+pollWorkers {
		t.Errorf("polled %d accounts while Redmine was down, want at most %d", polled, pollFailureLimit+pollWorkers)
	}
}

// TestPollKeyChecks - раз в час опрос проверяет ключ: сброшенный выключает
// привязку; нерасшифровываемый ключ выключает её без похода в Redmine.
func TestPollKeyChecks(t *testing.T) {
	redmine := &redmineStub{current: func(string, bool) (*domain.User, time.Time, error) {
		return nil, time.Time{}, domain.ErrUnauthorized
	}}
	svc, accounts, _, _ := watchService(t, redmine, at(0))

	stale := accounts.accounts["i25s0001"]
	stale.VerifiedAt = testNow.Add(-keyCheckEvery)
	accounts.accounts["i25s0001"] = stale
	if err := svc.pollAccount(context.Background(), &stale); err != nil {
		t.Fatalf("pollAccount() returned error: %v", err)
	}
	if accounts.accounts["i25s0001"].State != domain.AccountInvalid || redmine.count("issues") != 0 {
		t.Errorf("rejected key: state %s, %d list queries", accounts.accounts["i25s0001"].State, redmine.count("issues"))
	}

	linkedAccount(t, svc, accounts, "i25s0002", fakeKey, testNow)
	broken := accounts.accounts["i25s0002"]
	broken.SealedKey = []byte("not a sealed key")
	accounts.accounts["i25s0002"] = broken
	calls := len(redmine.calls)
	if err := svc.pollAccount(context.Background(), &broken); err != nil {
		t.Fatalf("pollAccount() returned error: %v", err)
	}
	if accounts.accounts["i25s0002"].State != domain.AccountInvalid || len(redmine.calls) != calls {
		t.Errorf("undecryptable key: state %s, Redmine calls %v", accounts.accounts["i25s0002"].State, redmine.calls[calls:])
	}
}
