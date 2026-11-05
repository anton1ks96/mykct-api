package config

import (
	"bytes"
	"encoding/base64"
	"slices"
	"testing"
	"time"
)

// TestParseWeekdays - дни активного опроса читаются как есть, а опечатка в
// .env должна ронять старт, а не молча оставлять воркер на холостом интервале.
func TestParseWeekdays(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want []time.Weekday
	}{
		{"значение по умолчанию", "Fri,Sat,Sun", []time.Weekday{time.Friday, time.Saturday, time.Sunday}},
		{"регистр и пробелы", " fri , SAT ", []time.Weekday{time.Friday, time.Saturday}},
		{"пустая строка", "", nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			days, err := parseWeekdays(tt.raw)
			if err != nil {
				t.Fatalf("parseWeekdays(%q) returned error: %v", tt.raw, err)
			}
			if len(days) != len(tt.want) {
				t.Fatalf("parseWeekdays(%q) = %v, want %v days", tt.raw, days, len(tt.want))
			}
			for _, day := range tt.want {
				if !days[day] {
					t.Errorf("parseWeekdays(%q) misses %v", tt.raw, day)
				}
			}
		})
	}
}

// TestParseWeekdaysRejectsUnknown - неизвестный день не проходит молча.
func TestParseWeekdaysRejectsUnknown(t *testing.T) {
	if _, err := parseWeekdays("Fri,Freitag"); err == nil {
		t.Error("parseWeekdays() accepted an unknown weekday")
	}
}

// setRequiredEnv заполняет обязательные переменные, без которых разбор конфига
// не доходит до проверяемых настроек.
func setRequiredEnv(t *testing.T) {
	t.Helper()

	t.Setenv("POSTGRES_PASSWORD", "test-password")
	t.Setenv("POSTGRES_DB", "mykct")
	t.Setenv("AUTH_JWT_SIGNING_KEY", "test-signing-key")
	t.Setenv("AUTH_TEST_MODE", "true")
	t.Setenv("SCHEDULE_PORTAL_URL", "https://portal.example")
	t.Setenv("ATTENDANCE_PORTAL_URL", "https://portal.example")
	t.Setenv("PERFORMANCE_PORTAL_URL", "https://portal.example")
}

// TestLeaderboardSecretRequired - включённый рейтинг без секрета должен ронять
// старт: без секрета псевдонимы сводятся к логинам перебором.
func TestLeaderboardSecretRequired(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("ATTENDANCE_LEADERBOARD_ENABLED", "true")

	var cfg Config
	if err := setFromEnv(&cfg); err == nil {
		t.Error("setFromEnv() accepted enabled leaderboard without alias secret")
	}
}

// TestLeaderboardSecretTooShort - короткий секрет не проходит.
func TestLeaderboardSecretTooShort(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("ATTENDANCE_LEADERBOARD_ENABLED", "true")
	t.Setenv("ATTENDANCE_LEADERBOARD_ALIAS_SECRET", "short")

	var cfg Config
	if err := setFromEnv(&cfg); err == nil {
		t.Error("setFromEnv() accepted an alias secret shorter than the minimum")
	}
}

// TestLeaderboardDisabledNeedsNoSecret - выключенному рейтингу секрет не нужен.
func TestLeaderboardDisabledNeedsNoSecret(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("ATTENDANCE_LEADERBOARD_ENABLED", "false")

	var cfg Config
	if err := setFromEnv(&cfg); err != nil {
		t.Fatalf("setFromEnv() returned error: %v", err)
	}
	if cfg.Attendance.Leaderboard.Enabled {
		t.Error("leaderboard is enabled, want disabled")
	}
}

// TestLeaderboardDefaults - дефолты разбираются и согласованы между собой.
func TestLeaderboardDefaults(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("ATTENDANCE_LEADERBOARD_ENABLED", "true")
	t.Setenv("ATTENDANCE_LEADERBOARD_ALIAS_SECRET", "0123456789abcdef0123456789abcdef")

	var cfg Config
	if err := setFromEnv(&cfg); err != nil {
		t.Fatalf("setFromEnv() returned error: %v", err)
	}

	lb := cfg.Attendance.Leaderboard
	if lb.TopSize != 10 {
		t.Errorf("TopSize = %d, want 10", lb.TopSize)
	}
	if lb.MinParticipants != 15 {
		t.Errorf("MinParticipants = %d, want 15", lb.MinParticipants)
	}
	if lb.RefreshInterval != time.Hour {
		t.Errorf("RefreshInterval = %v, want 1h", lb.RefreshInterval)
	}
	if lb.RefreshTTL != 6*time.Hour {
		t.Errorf("RefreshTTL = %v, want 6h", lb.RefreshTTL)
	}
	if lb.StudentDelay != 2*time.Second {
		t.Errorf("StudentDelay = %v, want 2s", lb.StudentDelay)
	}
	if lb.BatchSize != 40 {
		t.Errorf("BatchSize = %d, want 40", lb.BatchSize)
	}
	if lb.EmptyRunsLimit != 5 {
		t.Errorf("EmptyRunsLimit = %d, want 5", lb.EmptyRunsLimit)
	}
}

// TestLeaderboardMinParticipantsFloor - порог ниже допустимого не проходит:
// в выборке из пары человек рейтинг перестаёт быть анонимным.
func TestLeaderboardMinParticipantsFloor(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("ATTENDANCE_LEADERBOARD_ENABLED", "true")
	t.Setenv("ATTENDANCE_LEADERBOARD_ALIAS_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("ATTENDANCE_LEADERBOARD_MIN_PARTICIPANTS", "2")

	var cfg Config
	if err := setFromEnv(&cfg); err == nil {
		t.Error("setFromEnv() accepted a participants threshold below the floor")
	}
}

// TestLeaderboardTopSizeBelowThreshold - топ размером с порог публикует всю
// когорту в тот момент, когда она наименьшая и опознаётся легче всего.
func TestLeaderboardTopSizeBelowThreshold(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("ATTENDANCE_LEADERBOARD_ENABLED", "true")
	t.Setenv("ATTENDANCE_LEADERBOARD_ALIAS_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("ATTENDANCE_LEADERBOARD_TOP_SIZE", "10")
	t.Setenv("ATTENDANCE_LEADERBOARD_MIN_PARTICIPANTS", "10")

	var cfg Config
	if err := setFromEnv(&cfg); err == nil {
		t.Error("setFromEnv() accepted a top size equal to the participants threshold")
	}
}

// TestLeaderboardZeroDelayRejected - нулевая пауза снимает единственный тормоз
// перед порталом колледжа.
func TestLeaderboardZeroDelayRejected(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("ATTENDANCE_LEADERBOARD_ENABLED", "true")
	t.Setenv("ATTENDANCE_LEADERBOARD_ALIAS_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("ATTENDANCE_LEADERBOARD_STUDENT_DELAY", "0s")

	var cfg Config
	if err := setFromEnv(&cfg); err == nil {
		t.Error("setFromEnv() accepted a zero student delay")
	}
}

// TestTestModeRefusedInProduction - тестовый вход даёт любому логину admin...
// права администратора, в проде сервис с ним не стартует.
func TestTestModeRefusedInProduction(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("SENTRY_ENVIRONMENT", "production")

	var cfg Config
	if err := setFromEnv(&cfg); err == nil {
		t.Error("setFromEnv() accepted AUTH_TEST_MODE in production")
	}

	t.Setenv("SENTRY_ENVIRONMENT", "development")
	if err := setFromEnv(&cfg); err != nil {
		t.Errorf("setFromEnv() in development returned error: %v", err)
	}
}

// redmineSecret - ключ шифрования ключей API нужной длины.
func redmineSecret() string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, redmineKeySecretLen))
}

// setRedmineEnv включает Redmine на подставном адресе с годным секретом.
func setRedmineEnv(t *testing.T) {
	t.Helper()
	setRequiredEnv(t)
	t.Setenv("REDMINE_ENABLED", "true")
	t.Setenv("REDMINE_URL", "http://127.0.0.1:3100")
	t.Setenv("REDMINE_KEY_SECRET", redmineSecret())
}

// TestRedmineDisabledNeedsNoSecret - выключенный модуль не спрашивает секрет и
// берёт значения по умолчанию.
func TestRedmineDisabledNeedsNoSecret(t *testing.T) {
	setRequiredEnv(t)

	var cfg Config
	if err := setFromEnv(&cfg); err != nil {
		t.Fatalf("setFromEnv() returned error: %v", err)
	}

	r := cfg.Redmine
	if r.Enabled || r.URL != "https://pm.students.it-college.ru" || r.Timeout != 5*time.Second ||
		r.RequestBudget != cfg.Server.WriteTimeout-time.Second ||
		r.PollInterval != 5*time.Minute || r.CommentReminderDelay != 15*time.Minute ||
		r.DueReminderHour != 9 || !slices.Equal(r.DueSkipStatusIDs, []int64{3, 5}) ||
		r.AccountTTL != cfg.Auth.RefreshTokenTTL {
		t.Errorf("unexpected Redmine defaults: %+v", r)
	}
}

// TestRedmineSecret - включённый модуль без годного секрета не стартует: ключи
// API иначе лежали бы в базе открыто.
func TestRedmineSecret(t *testing.T) {
	for _, tc := range []struct {
		name   string
		secret string
		ok     bool
	}{
		{"нет секрета", "", false},
		{"не base64", "не-base64!", false},
		{"16 байт", base64.StdEncoding.EncodeToString(make([]byte, 16)), false},
		{"32 байта", redmineSecret(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setRedmineEnv(t)
			t.Setenv("REDMINE_KEY_SECRET", tc.secret)

			var cfg Config
			err := setFromEnv(&cfg)
			if (err == nil) != tc.ok {
				t.Fatalf("setFromEnv() error = %v, want ok = %v", err, tc.ok)
			}
			if tc.ok && len(cfg.Redmine.KeySecret) != redmineKeySecretLen {
				t.Errorf("KeySecret length = %d", len(cfg.Redmine.KeySecret))
			}
		})
	}
}

// TestRedmineURL - ключ API уходит в заголовке, поэтому http только до localhost.
func TestRedmineURL(t *testing.T) {
	for _, tc := range []struct {
		url string
		ok  bool
	}{
		{"https://pm.students.it-college.ru/", true},
		{"http://pm.students.it-college.ru", false},
		{"http://127.0.0.1:3100", true},
		{"http://localhost:3100", true},
		{"http://[::1]:3100", true},
		{"ftp://pm.students.it-college.ru", false},
		{"pm.students.it-college.ru", false},
		{"https://pm.students.it-college.ru/?key=1", false},
		{"https://user:pass@pm.students.it-college.ru", false},
	} {
		t.Run(tc.url, func(t *testing.T) {
			setRedmineEnv(t)
			t.Setenv("AUTH_TEST_MODE", "false")
			t.Setenv("LDAP_URL", "ldap://ldap.example")
			t.Setenv("REDMINE_URL", tc.url)

			var cfg Config
			err := setFromEnv(&cfg)
			if (err == nil) != tc.ok {
				t.Fatalf("setFromEnv() error = %v, want ok = %v", err, tc.ok)
			}
			if tc.ok && cfg.Redmine.URL[len(cfg.Redmine.URL)-1] == '/' {
				t.Errorf("URL %q keeps the trailing slash", cfg.Redmine.URL)
			}
		})
	}
}

// TestRedmineTestModeNeedsLoopback - тестовый вход с настоящим Redmine открыл бы
// любому сохранённые ключи, поэтому только подставной на localhost.
func TestRedmineTestModeNeedsLoopback(t *testing.T) {
	setRedmineEnv(t)
	t.Setenv("REDMINE_URL", "https://pm.students.it-college.ru")

	var cfg Config
	if err := setFromEnv(&cfg); err == nil {
		t.Error("setFromEnv() accepted AUTH_TEST_MODE with a real Redmine")
	}

	t.Setenv("REDMINE_URL", "http://localhost:3100")
	if err := setFromEnv(&cfg); err != nil {
		t.Errorf("setFromEnv() with a local Redmine returned error: %v", err)
	}
}

// TestRedmineLimits - опечатки в интервалах и списках роняют старт.
func TestRedmineLimits(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"REDMINE_TIMEOUT", "500ms"},
		{"REDMINE_TIMEOUT", "10s"},
		{"REDMINE_POLL_INTERVAL", "30s"},
		{"REDMINE_COMMENT_REMINDER_DELAY", "30s"},
		{"REDMINE_COMMENT_REMINDER_DELAY", "13h"},
		{"REDMINE_DUE_REMINDER_HOUR", "24"},
		{"REDMINE_DUE_REMINDER_HOUR", "-1"},
		{"REDMINE_DUE_SKIP_STATUS_IDS", "3,x"},
		{"REDMINE_DUE_SKIP_STATUS_IDS", "0"},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			setRedmineEnv(t)
			t.Setenv(tc.key, tc.value)

			var cfg Config
			if err := setFromEnv(&cfg); err == nil {
				t.Errorf("setFromEnv() accepted %s=%s", tc.key, tc.value)
			}
		})
	}
}
