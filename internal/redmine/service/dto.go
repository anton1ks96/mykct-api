package service

import "github.com/anton1ks96/mykct-api/internal/redmine/domain"

// AccountView - состояние привязки для клиента.
type AccountView struct {
	Linked      bool
	RedmineUser *domain.Ref // nil - не привязан
}
