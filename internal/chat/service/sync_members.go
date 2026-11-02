package service

import (
	"context"
	"fmt"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

// syncMembers сверяет состав стандартных чатов со снимком групп из токена:
// заводит недостающие чаты, вводит в положенные и выводит из лишних. Снимок,
// уже сверенный этим процессом, в базу не ходит.
func (s *Service) syncMembers(ctx context.Context, v *Viewer) error {
	op := logger.NewLogOp(ctx, log, "syncMembers")

	specs := scopes(v)
	state := syncState{groupsAt: v.GroupsAt.Unix(), hash: scopeHash(specs, v)}
	if v.GroupsAt.IsZero() {
		state.groupsAt = 0
	}

	s.mu.Lock()
	cached, ok := s.synced[v.ID]
	s.mu.Unlock()
	if ok && cached == state {
		return nil
	}

	res, err := s.chats.SyncMembers(ctx, &domain.MemberSync{
		UserID:    v.ID,
		UserName:  v.Name,
		UserRole:  v.Role,
		GroupsAt:  v.GroupsAt,
		ScopeHash: state.hash,
		Specs:     specs,
		SyncedAt:  s.now(),
	})
	if err != nil {
		return fmt.Errorf("failed to sync chat members: %w", err)
	}

	// Пропущенный снимок тоже запоминается: повтор с ним дал бы тот же пропуск
	s.mu.Lock()
	s.synced[v.ID] = state
	s.mu.Unlock()

	// Открытые потоки подписаны на старый набор чатов: выбитые, они
	// переподключатся с новым
	if res.Changed {
		op.Info().Str("user_id", v.ID).Int("chats", len(specs)).Msg("chat membership changed")
		s.events.DropUser(v.ID)
	}

	return nil
}
