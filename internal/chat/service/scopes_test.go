package service

import (
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/pkg/collegetime"
)

// student собирает студента ИТ25-11 со всеми группами и снимком 2 сентября 2026.
func student() *Viewer {
	return &Viewer{
		ID:            "i25s0001",
		Name:          "Иванов Иван",
		Role:          "student",
		Student:       true,
		AcademicGroup: "ИТ25-11",
		Profile:       "BE",
		EnglishGroup:  "B1.21",
		GroupsAt:      time.Date(2026, time.September, 2, 10, 0, 0, 0, collegetime.TZ()),
	}
}

// TestScopesForStudent - студенту полагаются чаты группы, курса, профиля и
// английского, отсортированные по ключу, курс - только для админов.
func TestScopesForStudent(t *testing.T) {
	specs := scopes(student())

	want := []domain.ChatSpec{
		{Kind: domain.KindCourse, ScopeKey: "course:ИТ25", Title: "ИТ25", WritePolicy: domain.WriteAdmins},
		{Kind: domain.KindEnglish, ScopeKey: "english:2026:ИТ25:B1.21", Title: "Английский B1.21", WritePolicy: domain.WriteMembers},
		{Kind: domain.KindGroup, ScopeKey: "group:ИТ25-11", Title: "ИТ25-11", WritePolicy: domain.WriteMembers},
		{Kind: domain.KindProfile, ScopeKey: "profile:ИТ25:BE", Title: "Профиль BE · ИТ25", WritePolicy: domain.WriteMembers},
	}
	if len(specs) != len(want) {
		t.Fatalf("scopes() = %+v, want %+v", specs, want)
	}
	for i := range want {
		if specs[i] != want[i] {
			t.Errorf("scopes()[%d] = %+v, want %+v", i, specs[i], want[i])
		}
	}
}

// TestScopesWithoutChats - без академической группы, преподавателю и
// администратору стандартных чатов нет.
func TestScopesWithoutChats(t *testing.T) {
	noGroup := student()
	noGroup.AcademicGroup = " "

	teacher := student()
	teacher.Student = false
	teacher.Role = "teacher"

	for name, v := range map[string]*Viewer{"без группы": noGroup, "преподаватель": teacher} {
		if specs := scopes(v); len(specs) != 0 {
			t.Errorf("%s: scopes() = %+v, want none", name, specs)
		}
	}
}

// TestScopesEnglishNeedsSnapshotTime - без времени снимка год английского не
// определить, и чата английского нет, а остальные есть.
func TestScopesEnglishNeedsSnapshotTime(t *testing.T) {
	v := student()
	v.GroupsAt = time.Time{}

	for _, spec := range scopes(v) {
		if spec.Kind == domain.KindEnglish {
			t.Fatalf("scopes() gave english chat without snapshot time: %+v", spec)
		}
	}
	if got := len(scopes(v)); got != 3 {
		t.Errorf("scopes() returned %d chats, want 3", got)
	}
}

// TestScopesNormalizeGroups - пробелы и регистр из каталога не плодят чаты.
func TestScopesNormalizeGroups(t *testing.T) {
	v := student()
	v.AcademicGroup = " ит25-11 "

	if specs := scopes(v); specs[2].ScopeKey != "group:ИТ25-11" {
		t.Errorf("scopes() group key = %q, want group:ИТ25-11", specs[2].ScopeKey)
	}
}

// TestAcademicYear - учебный год меняется 1 сентября по времени колледжа.
func TestAcademicYear(t *testing.T) {
	tz := collegetime.TZ()

	for _, tc := range []struct {
		at   time.Time
		want int
	}{
		{time.Date(2026, time.August, 31, 23, 59, 0, 0, tz), 2025},
		{time.Date(2026, time.September, 1, 0, 0, 0, 0, tz), 2026},
		{time.Date(2027, time.June, 30, 12, 0, 0, 0, tz), 2026},
		// 31 августа 20:00 UTC - уже 1 сентября в Екатеринбурге
		{time.Date(2026, time.August, 31, 20, 0, 0, 0, time.UTC), 2026},
	} {
		if got := academicYear(tc.at); got != tc.want {
			t.Errorf("academicYear(%v) = %d, want %d", tc.at, got, tc.want)
		}
	}
}

// TestChatTitleCourse - номер курса считается от года набора и учебного года.
func TestChatTitleCourse(t *testing.T) {
	now := time.Date(2026, time.November, 2, 12, 0, 0, 0, collegetime.TZ())

	for _, tc := range []struct {
		title string
		want  string
	}{
		{"ИТ25", "2 курс · ИТ25"},
		{"ИТ26", "1 курс · ИТ26"},
		{"ИТ27", "Курс ИТ27"},
		{"ИТ", "Курс ИТ"},
	} {
		chat := &domain.Chat{Kind: domain.KindCourse, Title: tc.title}
		if got := chatTitle(chat, now); got != tc.want {
			t.Errorf("chatTitle(%q) = %q, want %q", tc.title, got, tc.want)
		}
	}

	group := &domain.Chat{Kind: domain.KindGroup, Title: "ИТ25-11"}
	if got := chatTitle(group, now); got != "ИТ25-11" {
		t.Errorf("chatTitle(group) = %q, want ИТ25-11", got)
	}
}
