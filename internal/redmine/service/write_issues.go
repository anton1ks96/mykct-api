package service

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

// Поля изменения задачи, как их называет клиент в not_applied.
const (
	fieldStatus      = "status_id"
	fieldDescription = "description"
	fieldAssignee    = "assigned_to_id"
	fieldNotes       = "notes"
)

// CreateIssue создаёт задачу и возвращает её карточку. Идемпотентности нет:
// повтор создаст вторую задачу.
func (s *Service) CreateIssue(ctx context.Context, userID string, in CreateIssueInput) (*IssueCard, error) {
	op := logger.NewLogOp(ctx, log, "CreateIssue")
	ctx, cancel := s.requestContext(ctx)
	defer cancel()

	// Без отдельной проверки ключа: на запись Redmine сам отвечает 401
	account, err := s.openAccount(ctx, userID)
	if err != nil {
		logFailure(op, err, "failed to create redmine issue")
		return nil, err
	}

	id, err := s.redmine.CreateIssue(ctx, account.APIKey, domain.NewIssue{
		ProjectID:    in.ProjectID,
		TrackerID:    in.TrackerID,
		Subject:      strings.TrimSpace(in.Subject),
		Description:  in.Description,
		AssignedToID: in.AssignedToID,
		DueDate:      in.DueDate,
	})
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			err = domain.ErrProjectNotFound
		}
		err = s.redmineError(ctx, account, err)
		logFailure(op, err, "failed to create redmine issue")
		return nil, err
	}

	op.Completed().Str("user_id", userID).Int64("issue_id", id).Msg("redmine issue created")

	// Задача уже создана: сбой перечитывания не повод отвечать ошибкой, на которую
	// клиент повторит создание
	card, err := s.issueCard(ctx, account, id)
	if err != nil {
		op.Warn().Err(err).Int64("issue_id", id).Msg("failed to read created redmine issue")
		return &IssueCard{
			Issue:  &domain.Issue{ID: id, Project: domain.Ref{ID: in.ProjectID}, Subject: strings.TrimSpace(in.Subject)},
			WebURL: s.cfg.URL + "/issues/" + strconv.FormatInt(id, 10),
		}, nil
	}

	return card, nil
}

// UpdateIssue меняет задачу и сверяет результат: Redmine молча пропускает то,
// что запрещает workflow, такие поля возвращаются в NotApplied.
func (s *Service) UpdateIssue(ctx context.Context, userID string, id int64, in UpdateIssueInput) (*UpdateResult, error) {
	op := logger.NewLogOp(ctx, log, "UpdateIssue")
	ctx, cancel := s.requestContext(ctx)
	defer cancel()

	update := domain.IssueUpdate{
		StatusID:     in.StatusID,
		Description:  in.Description,
		AssignedToID: in.AssignedToID,
		Notes:        strings.TrimSpace(in.Notes),
	}
	if update.StatusID == nil && update.Description == nil && update.AssignedToID == nil && update.Notes == "" {
		return nil, domain.ErrNothingToUpdate
	}

	account, err := s.openAccount(ctx, userID)
	if err != nil {
		logFailure(op, err, "failed to update redmine issue")
		return nil, err
	}

	// 1. Изменение: 404 - задачу не видно, 403 - видно, но менять нельзя
	if err := s.redmine.UpdateIssue(ctx, account.APIKey, id, update); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			err = domain.ErrIssueNotFound
		}
		err = s.redmineError(ctx, account, err)
		logFailure(op, err, "failed to update redmine issue")
		return nil, err
	}

	op.Completed().Str("user_id", userID).Int64("issue_id", id).Msg("redmine issue updated")

	// 2. Сверка с перечитанной задачей. Изменения уже сохранены, поэтому сбой
	// перечитывания - карточка без данных, а не ошибка: повтор задвоил бы комментарий
	card, err := s.issueCard(ctx, account, id)
	if err != nil {
		op.Warn().Err(err).Int64("issue_id", id).Msg("failed to read updated redmine issue")
		return &UpdateResult{NotApplied: []string{}}, nil
	}

	return &UpdateResult{Card: card, NotApplied: notApplied(card.Issue, account.RedmineUserID, update)}, nil
}

// notApplied перечисляет поля запроса, которых нет в перечитанной задаче.
func notApplied(issue *domain.Issue, me int64, update domain.IssueUpdate) []string {
	fields := []string{}

	if update.StatusID != nil && issue.Status.ID != *update.StatusID {
		fields = append(fields, fieldStatus)
	}
	if update.Description != nil && normalizeText(issue.Description) != normalizeText(*update.Description) {
		fields = append(fields, fieldDescription)
	}
	if update.AssignedToID != nil && issue.AssignedToID() != max(*update.AssignedToID, 0) {
		fields = append(fields, fieldAssignee)
	}
	if update.Notes != "" && !hasMyNote(issue, me, update.Notes) {
		fields = append(fields, fieldNotes)
	}

	return fields
}

// hasMyNote проверяет, что моя последняя запись - этот комментарий: без права
// комментировать Redmine молча выбрасывает текст, а старый такой же не в счёт.
func hasMyNote(issue *domain.Issue, me int64, notes string) bool {
	for i := len(issue.Journals) - 1; i >= 0; i-- {
		if j := issue.Journals[i]; j.User.ID == me {
			return normalizeText(j.Notes) == normalizeText(notes)
		}
	}
	return false
}

// normalizeText сравнивает тексты как Redmine их хранит: переводы строк CRLF и
// пробелы по краям не в счёт.
func normalizeText(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}
