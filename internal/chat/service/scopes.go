package service

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/pkg/collegetime"
)

// scopes возвращает стандартные чаты, которые полагаются пользователю по
// снимку групп, в порядке ключа. Преподавателям и администраторам их нет:
// группы преподавателей из LDAP не читаются, а персонал и так видит все чаты.
func scopes(v *Viewer) []domain.ChatSpec {
	if !v.Student {
		return nil
	}

	group := normalizeGroup(v.AcademicGroup)
	course := courseFromGroup(group)
	if course == "" {
		return nil
	}

	specs := []domain.ChatSpec{
		{Kind: domain.KindGroup, ScopeKey: "group:" + group, Title: group, WritePolicy: domain.WriteMembers},
		// Курс - сотни человек, поэтому это канал объявлений
		{Kind: domain.KindCourse, ScopeKey: "course:" + course, Title: course, WritePolicy: domain.WriteAdmins},
	}

	// Группа профиля в LDAP одна на весь колледж, чат режется по набору
	if profile := normalizeGroup(v.Profile); profile != "" {
		specs = append(specs, domain.ChatSpec{
			Kind:        domain.KindProfile,
			ScopeKey:    "profile:" + course + ":" + profile,
			Title:       "Профиль " + profile + " · " + course,
			WritePolicy: domain.WriteMembers,
		})
	}

	// Год берётся из времени снимка, а не из текущей даты: прошлогодний снимок
	// держит студента в прошлогоднем чате его же группы, а не в чужом. Без
	// времени снимка год не определить - чата нет до обновления токена
	if english := normalizeGroup(v.EnglishGroup); english != "" && !v.GroupsAt.IsZero() {
		specs = append(specs, domain.ChatSpec{
			Kind:        domain.KindEnglish,
			ScopeKey:    fmt.Sprintf("english:%d:%s:%s", academicYear(v.GroupsAt), course, english),
			Title:       "Английский " + english,
			WritePolicy: domain.WriteMembers,
		})
	}

	slices.SortFunc(specs, func(a, b domain.ChatSpec) int { return cmp.Compare(a.ScopeKey, b.ScopeKey) })

	return specs
}

// scopeHash - отпечаток набора чатов, имени и роли: тот же снимок с другим
// набором (поменялись правила или ФИО) применяется заново.
func scopeHash(specs []domain.ChatSpec, v *Viewer) string {
	h := sha256.New()
	for _, spec := range specs {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", spec.ScopeKey, spec.Title, spec.WritePolicy)
	}
	fmt.Fprintf(h, "%s\x00%s", v.Name, v.Role)

	return hex.EncodeToString(h.Sum(nil))
}

// normalizeGroup убирает пробелы по краям и приводит регистр: в каталоге
// встречаются "ИТ25-11 " и подобное.
func normalizeGroup(group string) string {
	return strings.ToUpper(strings.TrimSpace(group))
}

// courseFromGroup выводит набор из академической группы: ИТ25-11 -> ИТ25.
// Копия одноимённой функции модуля посещаемости: модули друг в друга не лезут.
func courseFromGroup(group string) string {
	prefix, _, found := strings.Cut(group, "-")
	if !found || prefix == "" {
		return ""
	}

	return prefix
}

// academicYear - год начала учебного года, к которому относится момент: новый
// год начинается 1 сентября по времени колледжа.
func academicYear(t time.Time) int {
	local := t.In(collegetime.TZ())
	if local.Month() >= time.September {
		return local.Year()
	}
	return local.Year() - 1
}

// chatTitle - название чата для выдачи. Номер курса меняется каждый год,
// поэтому не хранится, а считается от года набора в коде: ИТ25 -> 2025.
func chatTitle(chat *domain.Chat, now time.Time) string {
	if chat.Kind != domain.KindCourse {
		return chat.Title
	}

	digits := strings.TrimLeftFunc(chat.Title, func(r rune) bool { return !unicode.IsDigit(r) })
	enrolled, err := strconv.Atoi(digits)
	if err != nil || len(digits) != 2 {
		return "Курс " + chat.Title
	}

	course := academicYear(now) - (2000 + enrolled) + 1
	if course < 1 {
		return "Курс " + chat.Title
	}

	return fmt.Sprintf("%d курс · %s", course, chat.Title)
}

// staffTitle дописывает к английскому набор и учебный год из ключа: студенту чат
// один, а персонал видит все годы и наборы с одинаковым названием.
func staffTitle(chat *domain.Chat, title string) string {
	parts := strings.SplitN(chat.ScopeKey, ":", 4) // english:2026:ИТ25:B1.21
	if chat.Kind != domain.KindEnglish || len(parts) != 4 {
		return title
	}
	year, err := strconv.Atoi(parts[1])
	if err != nil {
		return title
	}
	return fmt.Sprintf("%s · %s · %d/%02d", title, parts[2], year, (year+1)%100)
}
