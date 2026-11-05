// Package domain содержит доменные модели и ошибки модуля Redmine.
package domain

import (
	"errors"
	"strings"
)

// Ошибки ответа Redmine: их отдаёт клиент REST API.
var (
	// ErrUnauthorized - Redmine не принял пароль или ключ API (401).
	ErrUnauthorized = errors.New("redmine rejected the credentials")
	// ErrForbidden - Redmine запретил действие (403).
	ErrForbidden = errors.New("redmine forbids the action")
	// ErrNotFound - объекта нет или он не виден пользователю (404).
	ErrNotFound = errors.New("redmine object not found")
	// ErrUnavailable - Redmine не ответил как ожидалось: сеть, 5xx, редирект, не JSON.
	ErrUnavailable = errors.New("redmine unavailable")
)

// Ошибки модуля для обработчиков.
var (
	// ErrNotLinked - у пользователя нет привязки к Redmine или ключ перестал действовать.
	ErrNotLinked = errors.New("redmine account is not linked")
	// ErrInvalidCredentials - пароль Redmine не подошёл при привязке.
	ErrInvalidCredentials = errors.New("invalid redmine credentials")
	// ErrAccountMismatch - Redmine вернул учётку с другим логином.
	ErrAccountMismatch = errors.New("redmine account belongs to another login")
	// ErrIssueNotFound - задачи нет или она не видна пользователю.
	ErrIssueNotFound = errors.New("redmine issue not found")
	// ErrProjectNotFound - проекта нет или он не виден пользователю.
	ErrProjectNotFound = errors.New("redmine project not found")
	// ErrNothingToUpdate - в запросе изменения нет ни одного поля.
	ErrNothingToUpdate = errors.New("nothing to update")
)

// ValidationError - Redmine отклонил данные (422), Messages - его тексты.
type ValidationError struct {
	Messages []string
}

// Error склеивает тексты Redmine.
func (e *ValidationError) Error() string {
	return "redmine validation failed: " + strings.Join(e.Messages, "; ")
}
