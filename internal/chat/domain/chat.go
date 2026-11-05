// Package domain содержит доменные модели и ошибки модуля чатов.
package domain

import (
	"time"

	"github.com/google/uuid"
)

// Виды стандартных чатов: заводятся сами по снимку групп из LDAP.
const (
	// KindGroup - академическая группа: ИТ25-11.
	KindGroup = "group"
	// KindCourse - набор, все группы одного года поступления: ИТ25.
	KindCourse = "course"
	// KindProfile - профиль обучения внутри набора: BE набора ИТ24.
	KindProfile = "profile"
	// KindEnglish - группа английского на учебный год.
	KindEnglish = "english"
)

// SyncedKinds - виды чатов, составом которых управляет синхронизация из LDAP.
// Членство в остальных она не трогает.
var SyncedKinds = []string{KindGroup, KindCourse, KindProfile, KindEnglish}

// Политики записи в чат.
const (
	// WriteMembers - пишут все участники.
	WriteMembers = "members"
	// WriteAdmins - пишут только администраторы и преподаватели, остальные читают.
	WriteAdmins = "admins"
)

// Chat - чат.
type Chat struct {
	ID            uuid.UUID
	Kind          string
	ScopeKey      string // Область чата, уникальна: group:ИТ25-11
	Title         string // У курсового - код набора, номер курса считается при выдаче
	WritePolicy   string // WriteMembers или WriteAdmins
	LastSeq       int64  // Номер последнего сообщения
	LastMessageAt time.Time
	CreatedAt     time.Time
}

// ChatSpec - стандартный чат, который полагается пользователю по его группам.
type ChatSpec struct {
	Kind        string
	ScopeKey    string
	Title       string
	WritePolicy string
}

// ChatAccess - чат и то, состоит ли в нём пользователь.
type ChatAccess struct {
	Chat
	Member bool
}

// Member - участник чата для списка участников.
type Member struct {
	UserID   string // Логин
	UserName string // ФИО из снимка
	UserRole string // student, teacher, admin
}

// ChatSummary - чат в списке пользователя: с отметкой прочтения и последним
// неудалённым сообщением.
type ChatSummary struct {
	Chat
	LastReadSeq int64    // У персонала, который не участник, равна LastSeq
	UnreadCount int64    // Неудалённые сообщения новее отметки прочтения
	LastMessage *Message // nil - сообщений нет
}

// MemberSync - снимок групп пользователя, который синхронизация переносит в
// состав стандартных чатов.
type MemberSync struct {
	UserID    string
	UserName  string
	UserRole  string
	GroupsAt  time.Time  // Время снимка; нулевое - токен без времени, считается самым старым
	ScopeHash string     // Отпечаток набора чатов, имени и роли
	Specs     []ChatSpec // Чаты, которые полагаются по снимку, в порядке ScopeKey
	SyncedAt  time.Time
}

// SyncResult - итог синхронизации членства.
type SyncResult struct {
	Applied bool // false - в базе снимок не старее, ничего не менялось
	Changed bool // Пользователь вступил в чат или вышел из него
}
