package handler

import "github.com/anton1ks96/mykct-api/internal/auth/domain"

// signInRequest - учётные данные для входа. Cookie - веб-клиент: refresh-токен
// уходит HttpOnly-кукой, а не в теле; Remember - кука живёт весь срок сессии.
type signInRequest struct {
	Username string `json:"username" binding:"required"`
	Password string `json:"password" binding:"required,min=6"`
	Cookie   bool   `json:"cookie"`
	Remember bool   `json:"remember"`
}

// refreshTokenRequest - refresh-токен для ротации. Веб не ротирует, поэтому
// токен только в теле.
type refreshTokenRequest struct {
	RefreshToken string `json:"refresh_token" binding:"required"`
}

// sessionRequest - refresh-токен для выхода и выдачи access-токена. Пустой -
// берётся из куки веб-клиента.
type sessionRequest struct {
	RefreshToken string `json:"refresh_token"`
}

// userInfo - профиль пользователя в ответах.
type userInfo struct {
	ID            string `json:"id"`
	Username      string `json:"username"`
	Role          string `json:"role"`
	AcademicGroup string `json:"academic_group,omitempty"`
	Profile       string `json:"profile,omitempty"`
	Subgroup      string `json:"subgroup,omitempty"`
	EnglishGroup  string `json:"english_group,omitempty"`
}

// signInResponse - пара токенов и профиль вошедшего пользователя. Веб-клиенту
// refresh-токен уходит кукой, в теле его нет.
type signInResponse struct {
	AccessToken      string   `json:"access_token"`
	RefreshToken     string   `json:"refresh_token,omitempty"`
	AccessExpiresIn  int      `json:"access_expires_in"`  // Секунд до истечения access
	RefreshExpiresIn int      `json:"refresh_expires_in"` // Секунд до истечения refresh
	User             userInfo `json:"user"`
}

// refreshTokenResponse - новый refresh-токен взамен предъявленного.
type refreshTokenResponse struct {
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

// accessTokenResponse - новый access-токен и профиль из снимка сессии.
type accessTokenResponse struct {
	AccessToken string   `json:"access_token"`
	ExpiresIn   int      `json:"expires_in"`
	User        userInfo `json:"user"`
}

// signOutResponse - подтверждение выхода.
type signOutResponse struct {
	Message string `json:"message"`
}

// newUserInfo переводит доменный профиль в DTO ответа.
func newUserInfo(user *domain.UserExtended) userInfo {
	return userInfo{
		ID:            user.ID,
		Username:      user.Username,
		Role:          user.Role,
		AcademicGroup: user.AcademicGroup,
		Profile:       user.Profile,
		Subgroup:      user.Subgroup,
		EnglishGroup:  user.EnglishGroup,
	}
}
