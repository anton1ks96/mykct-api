package service

import (
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
)

// Пределы текста push: заголовок - номер и тема задачи, текст - начало комментария.
const (
	pushTitleLength = 80
	pushBodyLength  = 150
)

// notificationTTL - сколько ключ события хранится после него: дольше окна
// повторного разбора и предела рассылки с запасом.
const notificationTTL = 48 * time.Hour

// watchContext - что нужно разбору изменений одной задачи.
type watchContext struct {
	userID        string           // Логин приложения
	me            int64            // id пользователя в Redmine
	since         time.Time        // Начало окна опроса
	statuses      map[int64]string // Имена статусов для текста push
	reminderDelay time.Duration    // Через сколько напоминать о комментарии
}

// detectEvents находит в задаче события для push пользователю. Чистая функция:
// повторный разбор того же окна даёт те же ключи.
func detectEvents(w watchContext, issue *domain.Issue) []domain.Notification {
	events := reminderEvents(w, issue)
	if issue.AssignedToID() != w.me {
		return events
	}

	title := pushTitle(issue)
	if j := doneTransition(issue); j != nil && !j.CreatedOn.Before(w.since) && !hasResult(issue) {
		events = append(events, w.event("r:"+strconv.FormatInt(j.ID, 10), domain.EventMissingResult, issue, j.ID, title,
			"Задача в Done без результата. Добавьте ссылку или опишите выполненную работу в комментарии.", j.CreatedOn))
	}

	// 1. Назначили на меня: последний такой журнал другого человека в окне, а без
	// журналов о назначении - создание задачи сразу на меня
	assignJournal := int64(0)
	hasAssignJournals := false
	for i := len(issue.Journals) - 1; i >= 0; i-- {
		j := &issue.Journals[i]
		d, ok := j.Detail("assigned_to_id")
		if !ok {
			continue
		}
		hasAssignJournals = true
		if assignJournal == 0 && d.NewValue == strconv.FormatInt(w.me, 10) && j.User.ID != w.me && !j.CreatedOn.Before(w.since) {
			assignJournal = j.ID
			events = append(events, w.event("a:j:"+strconv.FormatInt(j.ID, 10), domain.EventAssigned, issue, j.ID,
				title, j.User.Name+": задача назначена на вас", j.CreatedOn))
		}
	}
	if !hasAssignJournals && issue.Author.ID != w.me && !issue.CreatedOn.Before(w.since) {
		events = append(events, w.event("a:c:"+strconv.FormatInt(issue.ID, 10), domain.EventAssigned, issue, 0,
			title, issue.Author.Name+": новая задача на вас", issue.CreatedOn))
	}

	// 2. Комментарий или смена статуса другим человеком
	for i := range issue.Journals {
		j := &issue.Journals[i]
		if j.User.ID == w.me || j.ID == assignJournal || j.CreatedOn.Before(w.since) {
			continue
		}

		status := ""
		if d, ok := j.Detail("status_id"); ok {
			status = "статус «" + statusName(w.statuses, d.OldValue) + "» → «" + statusName(w.statuses, d.NewValue) + "»"
		}

		key := "j:" + strconv.FormatInt(j.ID, 10)
		switch notes := strings.TrimSpace(j.Notes); {
		case notes != "" && status != "":
			events = append(events, w.event(key, domain.EventComment, issue, j.ID, title,
				j.User.Name+": "+status+". "+notes, j.CreatedOn))
		case notes != "":
			events = append(events, w.event(key, domain.EventComment, issue, j.ID, title, j.User.Name+": "+notes, j.CreatedOn))
		case status != "":
			events = append(events, w.event(key, domain.EventStatus, issue, j.ID, title, j.User.Name+": "+status, j.CreatedOn))
		}
	}

	return events
}

// reminderEvents - напоминания о комментарии: мои изменения полей без текста.
// Отправка отложена и перед ней перепроверяется (isMyLastJournal).
func reminderEvents(w watchContext, issue *domain.Issue) []domain.Notification {
	var events []domain.Notification
	for i := range issue.Journals {
		j := &issue.Journals[i]
		// Для Done действует отдельная проверка результата вместо общего напоминания.
		if d, ok := j.Detail("status_id"); ok && (strings.EqualFold(strings.TrimSpace(statusName(w.statuses, d.NewValue)), "Done") || (isDone(issue.Status) && d.NewValue == strconv.FormatInt(issue.Status.ID, 10))) {
			continue
		}
		if j.User.ID != w.me || strings.TrimSpace(j.Notes) != "" || !j.ChangesFields() || j.CreatedOn.Before(w.since) {
			continue
		}
		event := w.event("c:"+strconv.FormatInt(j.ID, 10), domain.EventCommentReminder, issue, j.ID, pushTitle(issue),
			"Вы изменили задачу - оставьте комментарий", j.CreatedOn)
		event.SendAt = j.CreatedOn.Add(w.reminderDelay)
		events = append(events, event)
	}
	return events
}

// isMyLastJournal сообщает, что journalID - моя последняя запись с текстом или правкой
// полей: запись только с файлом или связью напоминание не снимает.
func isMyLastJournal(issue *domain.Issue, me, journalID int64) bool {
	for i := len(issue.Journals) - 1; i >= 0; i-- {
		if j := &issue.Journals[i]; j.User.ID == me && (strings.TrimSpace(j.Notes) != "" || j.ChangesFields()) {
			return j.ID == journalID
		}
	}
	return false
}

// event собирает событие с отправкой сразу.
func (w watchContext) event(key, kind string, issue *domain.Issue, journalID int64, title, body string,
	occurred time.Time) domain.Notification {
	return domain.Notification{
		UserID:     w.userID,
		Key:        key,
		Kind:       kind,
		IssueID:    issue.ID,
		JournalID:  journalID,
		Title:      title,
		Body:       truncate(body, pushBodyLength),
		OccurredAt: occurred,
		SendAt:     occurred,
		ExpiresAt:  occurred.Add(notificationTTL),
	}
}

// pushTitle - «#9962 Тема задачи».
func pushTitle(issue *domain.Issue) string {
	return truncate("#"+strconv.FormatInt(issue.ID, 10)+" "+issue.Subject, pushTitleLength)
}

// truncate обрезает текст по символам и схлопывает переводы строк.
func truncate(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit-1]) + "…"
}
