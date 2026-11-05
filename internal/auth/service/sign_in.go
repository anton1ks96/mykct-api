package service

import (
	"context"
	"strings"
	"time"

	"github.com/anton1ks96/mykct-api/internal/auth/domain"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

// SignIn проверяет учётные данные в каталоге, заводит refresh-сессию и выдаёт
// пару токенов.
func (s *Service) SignIn(ctx context.Context, input SignInInput) (*SignInOutput, error) {
	op := logger.NewLogOp(ctx, log, "SignIn")
	op.Started().Str("user_id", input.UserID).Msg("sign in requested")

	if input.UserID == "" || input.Password == "" {
		return nil, domain.ErrInvalidCredentials
	}

	// 1. Профиль пользователя: заглушка в тестовом режиме либо каталог колледжа
	user, groupsRead, err := s.resolveUser(ctx, input)
	if err != nil {
		logFailure(op, err, "sign in failed")
		return nil, err
	}

	// Время снимка групп - время входа, из сессии оно попадёт и в следующие
	// access-токены. Группы не прочитались - времени нет: пустой снимок не
	// должен вытеснить из чатов настоящий
	now := time.Now()
	if groupsRead {
		user.GroupsAt = now
	}

	// 2. Выпуск пары токенов
	accessToken, err := s.tokens.newAccessToken(user)
	if err != nil {
		op.Failed(err).Str("user_id", user.ID).Msg("failed to issue access token")
		return nil, err
	}

	refreshToken, err := newRefreshToken()
	if err != nil {
		op.Failed(err).Str("user_id", user.ID).Msg("failed to issue refresh token")
		return nil, err
	}

	// 3. Сессия хранит снимок профиля, чтобы refresh и access не ходили в каталог
	session := &domain.RefreshSession{
		TokenHash:     hashToken(refreshToken),
		UserID:        user.ID,
		Username:      user.Username,
		Role:          user.Role,
		AcademicGroup: user.AcademicGroup,
		Profile:       user.Profile,
		Subgroup:      user.Subgroup,
		EnglishGroup:  user.EnglishGroup,
		GroupsAt:      user.GroupsAt,
		ExpiresAt:     now.Add(s.refreshTokenTTL),
		CreatedAt:     now,
	}

	if err := s.sessions.Save(ctx, session); err != nil {
		op.Failed(err).Str("user_id", user.ID).Msg("failed to save refresh session")
		return nil, err
	}

	// 4. Пароль в руках только сейчас: наблюдатель (привязка Redmine) берёт его
	// без ожидания и не хранит
	if s.observer != nil {
		s.observer.SignedIn(user.ID, input.Password)
	}

	op.Completed().Str("user_id", user.ID).Str("role", user.Role).Msg("signed in")

	return &SignInOutput{
		AccessToken:      accessToken,
		RefreshToken:     refreshToken,
		AccessExpiresIn:  s.accessTokenTTL,
		RefreshExpiresIn: s.refreshTokenTTL,
		User:             user,
	}, nil
}

// resolveUser возвращает профиль пользователя из каталога или заглушку и то,
// прочитались ли его группы.
func (s *Service) resolveUser(ctx context.Context, input SignInInput) (*domain.UserExtended, bool, error) {
	if s.testMode {
		return testUser(input.UserID), true, nil
	}

	if err := s.directory.Authenticate(ctx, input.UserID, input.Password); err != nil {
		return nil, false, err
	}

	user, err := s.directory.GetByID(ctx, input.UserID, input.Password)
	if err != nil {
		return nil, false, err
	}

	// Учебных групп у преподавателей и администраторов нет
	if user.Role == domain.RoleTeacher || user.Role == domain.RoleAdmin {
		return domain.NewUserExtended(user, &domain.UserGroups{}), true, nil
	}

	groups, err := s.directory.GetUserGroups(ctx, input.UserID, input.Password)
	if err != nil {
		// Неполный профиль лучше отказа во входе
		log.Warn().Err(err).Str("user_id", input.UserID).Msg("failed to fetch user groups")
		return domain.NewUserExtended(user, &domain.UserGroups{}), false, nil
	}

	return domain.NewUserExtended(user, groups), true, nil
}

// testUser - заглушка профиля для разработки без доступа к каталогу колледжа.
// Роль задаётся логином, а логин попадает в имя: иначе в тестовом режиме не
// отличить отправителей в чате и не проверить действия администратора.
func testUser(userID string) *domain.UserExtended {
	switch {
	case strings.HasPrefix(userID, "admin"):
		return &domain.UserExtended{ID: userID, Username: "Администратор " + userID, Role: domain.RoleAdmin}
	case strings.HasPrefix(userID, "teacher"):
		return &domain.UserExtended{ID: userID, Username: "Преподаватель " + userID, Role: domain.RoleTeacher}
	}

	return &domain.UserExtended{
		ID:            userID,
		Username:      "Студент " + userID,
		Role:          domain.RoleStudent,
		AcademicGroup: "ИТ25-11",
		Profile:       "BE",
		Subgroup:      "Подгр1",
		EnglishGroup:  "B1.21",
	}
}
