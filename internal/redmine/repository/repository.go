// Package repository описывает хранилища модуля Redmine: REST API Redmine и
// таблицы привязок в PostgreSQL.
package repository

import (
	"context"
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
)

// Accounts - привязки пользователей к Redmine. Реализуется postgres.AccountRepository.
type Accounts interface {
	// Upsert сохраняет привязку с новым ключом в состоянии active. У активной
	// привязки того же пользователя Redmine курсор опроса не сбрасывается.
	Upsert(ctx context.Context, account *domain.Account) error
	// Get возвращает непротухшую привязку любого состояния или ErrNotLinked.
	Get(ctx context.Context, userID string) (*domain.Account, error)
	// Delete удаляет привязку; повтор - не ошибка.
	Delete(ctx context.Context, userID string) error
	// MarkInvalid переводит привязку в invalid, только если ключ в базе всё тот же:
	// свежая привязка, сохранённая за это время, не пострадает.
	MarkInvalid(ctx context.Context, userID string, sealedKey []byte) error
	// Touch отмечает проверку ключа и продлевает срок привязки.
	Touch(ctx context.Context, userID string, verifiedAt, expiresAt time.Time) error
}

// Redmine - REST API Redmine от имени пользователя. Ключ API передаётся в
// каждом вызове. Реализуется rest.Client.
type Redmine interface {
	// CurrentUserByPassword входит паролем (Basic) и возвращает пользователя с
	// ключом API и время Redmine. Нужен только для привязки.
	CurrentUserByPassword(ctx context.Context, login, password string) (*domain.User, time.Time, error)
	// CurrentUser возвращает владельца ключа; 401 - ключ недействителен.
	CurrentUser(ctx context.Context, apiKey string, withMemberships bool) (*domain.User, time.Time, error)
	// Issues возвращает страницу задач по фильтрам.
	Issues(ctx context.Context, apiKey string, q domain.IssueQuery) (*domain.IssuePage, error)
	// Issue возвращает карточку: журналы, вложения и разрешённые статусы.
	Issue(ctx context.Context, apiKey string, id int64) (*domain.Issue, error)
	// IssueJournals возвращает задачу с журналами - для опроса изменений.
	IssueJournals(ctx context.Context, apiKey string, id int64) (*domain.Issue, error)
	// CreateIssue создаёт задачу и возвращает её id.
	CreateIssue(ctx context.Context, apiKey string, in domain.NewIssue) (int64, error)
	// UpdateIssue меняет задачу. Redmine молча пропускает запрещённое workflow.
	UpdateIssue(ctx context.Context, apiKey string, id int64, in domain.IssueUpdate) error
	// Project возвращает проект с трекерами и участниками-пользователями.
	Project(ctx context.Context, apiKey string, id int64) (*domain.Project, error)
	// Statuses возвращает все статусы задач.
	Statuses(ctx context.Context, apiKey string) ([]domain.Status, error)
}
