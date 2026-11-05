package service

import (
	"testing"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
)

// TestReminderIgnoresFileOnlyJournal - запись только с файлом или связью не
// снимает напоминание о более раннем изменении без комментария.
func TestReminderIgnoresFileOnlyJournal(t *testing.T) {
	me := domain.Ref{ID: 282}
	issue := myIssue(
		domain.Journal{ID: 40, User: me, Details: []domain.JournalDetail{attr("status_id", "1", "3")}},
		domain.Journal{ID: 41, User: me, Details: []domain.JournalDetail{{Property: "attachment", Name: "7", NewValue: "отчёт.pdf"}}},
	)
	if !isMyLastJournal(issue, 282, 40) {
		t.Error("file-only journal cancelled the comment reminder")
	}
}
