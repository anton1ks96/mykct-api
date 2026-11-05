package domain

import "time"

// Состояния привязки.
const (
	// AccountActive - ключ рабочий.
	AccountActive = "active"
	// AccountInvalid - Redmine не принял ключ, нужна новая привязка.
	AccountInvalid = "invalid"
)

// Account - привязка пользователя приложения к Redmine.
type Account struct {
	UserID        string    // Логин приложения, в Redmine тот же
	RedmineUserID int64     // id пользователя в Redmine
	RedmineName   string    // Имя в Redmine: «Фамилия Имя»
	APIKey        string    // Открытый ключ API: только в памяти, в базу не попадает
	SealedKey     []byte    // Зашифрованный ключ, как он лежит в базе
	State         string    // AccountActive или AccountInvalid
	PollCursor    time.Time // С какого updated_on (часы Redmine) читать изменения
	VerifiedAt    time.Time // Когда ключ последний раз проверен
	DueCheckedOn  string    // День колледжа YYYY-MM-DD, за который собраны напоминания о сроке
	LinkedAt      time.Time
	ExpiresAt     time.Time
}
