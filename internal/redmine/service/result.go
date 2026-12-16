package service

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
)

var (
	resultLink      = regexp.MustCompile("(?i)https?://[^\\s<>]+")
	resultReference = regexp.MustCompile("(?i)(^|[^\\pL\\pN_])(pr|pull[ -]request|пулл?[ -]?реквест[а-я]*|commits?|коммит[а-я]*|branch(es)?|вет(к(а|и|у|е|ой|ою|ам|ами|ах)|ок|в(ь|и|ей|ью|ям|ями|ях)))($|[^\\pL_])")
	sentenceEnd     = regexp.MustCompile("[.!?…]+(\\s+|$)|\\n+")
	// Приближённая проверка: хотя бы в одной фразе есть признак выполненного действия.
	completedAction = regexp.MustCompile("(?i)^([а-яё]{2,}(ал|ял|ил|ыл|ёл|ел|нул|ен|ан|ян|ён|ыт)(а|и|о|ы)?(ся|сь)?|снят[аоы]?|принят[аоы]?|вн[её]с(ла|ли)?|исправлен[аоы]?|[a-z]{3,}ed|built|wrote|ran|fixed|added|updated)$")
	word            = regexp.MustCompile("[\\pL\\pN]+")
)

func isDone(status domain.Status) bool {
	return strings.EqualFold(strings.TrimSpace(status.Name), "Done")
}

// Описание подтверждает результат только ссылкой. Предложения разных
// комментариев не складываем, короткие подтверждения не учитываем.
func hasResult(issue *domain.Issue) bool {
	if resultLink.MatchString(issue.Description) {
		return true
	}
	for _, j := range issue.Journals {
		if resultLink.MatchString(j.Notes) || resultReference.MatchString(j.Notes) || describesWork(j.Notes) {
			return true
		}
	}
	return false
}

func describesWork(notes string) bool {
	count := 0
	action := false
	for _, part := range sentenceEnd.Split(strings.ToLower(notes), -1) {
		words := word.FindAllString(part, -1)
		if len(words) == 0 {
			continue
		}
		switch strings.Join(words, " ") {
		case "готово", "сделано", "закрываю", "принимаю работу", "работу принимаю", "работа сделана", "всё готово", "все готово", "всё сделано", "все сделано", "закрываю задачу", "задачу закрываю", "прошу проверить":
			continue
		}
		for _, token := range words {
			if completedAction.MatchString(token) {
				action = true
				break
			}
		}
		count++
		if count >= 2 && action {
			return true
		}
	}
	return false
}

// Проверяем только последний переход. При повторном открытии и завершении
// задачи новый журнал получит собственный ключ.
func doneTransition(issue *domain.Issue) *domain.Journal {
	if !isDone(issue.Status) {
		return nil
	}
	for i := len(issue.Journals) - 1; i >= 0; i-- {
		j := &issue.Journals[i]
		if d, ok := j.Detail("status_id"); ok {
			if d.NewValue == strconv.FormatInt(issue.Status.ID, 10) && d.OldValue != d.NewValue {
				return j
			}
			return nil
		}
	}
	return nil
}
