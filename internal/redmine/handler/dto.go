package handler

import (
	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/internal/redmine/service"
)

// linkRequest - привязка паролем Redmine.
type linkRequest struct {
	Password string `json:"password" binding:"required,max=256"`
}

// refResponse - пользователь, проект, трекер или приоритет Redmine.
type refResponse struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// accountResponse - состояние привязки.
type accountResponse struct {
	Linked      bool         `json:"linked"`
	RedmineUser *refResponse `json:"redmine_user"`
}

// toRef переводит ссылку Redmine в ответ.
func toRef(ref domain.Ref) refResponse {
	return refResponse{ID: ref.ID, Name: ref.Name}
}

// toAccountResponse переводит привязку в ответ.
func toAccountResponse(account *service.AccountView) accountResponse {
	resp := accountResponse{Linked: account.Linked}
	if account.RedmineUser != nil {
		user := toRef(*account.RedmineUser)
		resp.RedmineUser = &user
	}
	return resp
}
