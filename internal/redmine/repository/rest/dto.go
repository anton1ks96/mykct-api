package rest

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
)

// refRow - ссылка {id, name} в ответах Redmine.
type refRow struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (r refRow) toDomain() domain.Ref {
	return domain.Ref{ID: r.ID, Name: r.Name}
}

// statusRow - статус задачи.
type statusRow struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	IsClosed bool   `json:"is_closed"`
}

func (s statusRow) toDomain() domain.Status {
	return domain.Status{ID: s.ID, Name: s.Name, IsClosed: s.IsClosed}
}

// userResponse - ответ /users/current.json.
type userResponse struct {
	User userRow `json:"user"`
}

// userRow - пользователь Redmine. Ключ API приходит только владельцу.
type userRow struct {
	ID          int64           `json:"id"`
	Login       string          `json:"login"`
	Firstname   string          `json:"firstname"`
	Lastname    string          `json:"lastname"`
	APIKey      string          `json:"api_key"`
	Memberships []membershipRow `json:"memberships"`
}

// toDomain собирает имя как в Redmine колледжа: «Фамилия Имя».
func (u userRow) toDomain() *domain.User {
	user := &domain.User{
		ID:     u.ID,
		Login:  u.Login,
		Name:   strings.TrimSpace(u.Lastname + " " + u.Firstname),
		APIKey: u.APIKey,
	}
	for _, m := range u.Memberships {
		membership := domain.Membership{Project: m.Project.toDomain()}
		for _, r := range m.Roles {
			membership.Roles = append(membership.Roles, r.toDomain())
		}
		user.Memberships = append(user.Memberships, membership)
	}
	return user
}

// membershipRow - участие в проекте: пользователя или группы.
type membershipRow struct {
	Project refRow   `json:"project"`
	User    *refRow  `json:"user"`
	Group   *refRow  `json:"group"`
	Roles   []refRow `json:"roles"`
}

// membershipsResponse - страница /projects/:id/memberships.json.
type membershipsResponse struct {
	Memberships []membershipRow `json:"memberships"`
	TotalCount  int             `json:"total_count"`
}

// projectResponse - ответ /projects/:id.json.
type projectResponse struct {
	Project struct {
		ID       int64    `json:"id"`
		Name     string   `json:"name"`
		Trackers []refRow `json:"trackers"`
	} `json:"project"`
}

// statusesResponse - ответ /issue_statuses.json.
type statusesResponse struct {
	Statuses []statusRow `json:"issue_statuses"`
}

// issuesResponse - страница /issues.json.
type issuesResponse struct {
	Issues     []issueRow `json:"issues"`
	TotalCount int        `json:"total_count"`
}

// issueResponse - ответ /issues/:id.json и создания задачи.
type issueResponse struct {
	Issue issueRow `json:"issue"`
}

// issueRow - задача. null в строковых полях разбирается пустой строкой.
type issueRow struct {
	ID              int64           `json:"id"`
	Project         refRow          `json:"project"`
	Tracker         refRow          `json:"tracker"`
	Status          statusRow       `json:"status"`
	Priority        refRow          `json:"priority"`
	Author          refRow          `json:"author"`
	AssignedTo      *refRow         `json:"assigned_to"`
	Subject         string          `json:"subject"`
	Description     string          `json:"description"`
	StartDate       string          `json:"start_date"`
	DueDate         string          `json:"due_date"`
	DoneRatio       int             `json:"done_ratio"`
	CreatedOn       time.Time       `json:"created_on"`
	UpdatedOn       time.Time       `json:"updated_on"`
	Attachments     []attachmentRow `json:"attachments"`
	Journals        []journalRow    `json:"journals"`
	AllowedStatuses []statusRow     `json:"allowed_statuses"`
}

func (r *issueRow) toDomain() domain.Issue {
	issue := domain.Issue{
		ID:          r.ID,
		Project:     r.Project.toDomain(),
		Tracker:     r.Tracker.toDomain(),
		Status:      r.Status.toDomain(),
		Priority:    r.Priority.toDomain(),
		Subject:     r.Subject,
		Description: r.Description,
		Author:      r.Author.toDomain(),
		StartDate:   r.StartDate,
		DueDate:     r.DueDate,
		DoneRatio:   r.DoneRatio,
		CreatedOn:   r.CreatedOn.UTC(),
		UpdatedOn:   r.UpdatedOn.UTC(),
	}
	if r.AssignedTo != nil {
		assigned := r.AssignedTo.toDomain()
		issue.AssignedTo = &assigned
	}
	for _, a := range r.Attachments {
		issue.Attachments = append(issue.Attachments, a.toDomain())
	}
	for _, j := range r.Journals {
		issue.Journals = append(issue.Journals, j.toDomain())
	}
	// Redmine разворачивает историю по настройке пользователя «комментарии в обратном
	// порядке» и в API тоже; модуль всегда работает со старыми записями сначала
	slices.SortStableFunc(issue.Journals, func(a, b domain.Journal) int {
		return cmp.Or(a.CreatedOn.Compare(b.CreatedOn), cmp.Compare(a.ID, b.ID))
	})
	for _, s := range r.AllowedStatuses {
		issue.AllowedStatuses = append(issue.AllowedStatuses, s.toDomain())
	}
	return issue
}

// attachmentRow - сведения о файле задачи.
type attachmentRow struct {
	ID          int64     `json:"id"`
	Filename    string    `json:"filename"`
	Filesize    int64     `json:"filesize"`
	ContentType string    `json:"content_type"`
	Author      refRow    `json:"author"`
	CreatedOn   time.Time `json:"created_on"`
}

func (a attachmentRow) toDomain() domain.Attachment {
	return domain.Attachment{
		ID:          a.ID,
		Filename:    a.Filename,
		Filesize:    a.Filesize,
		ContentType: a.ContentType,
		Author:      a.Author.toDomain(),
		CreatedOn:   a.CreatedOn.UTC(),
	}
}

// journalRow - запись истории задачи.
type journalRow struct {
	ID           int64       `json:"id"`
	User         refRow      `json:"user"`
	Notes        string      `json:"notes"`
	PrivateNotes bool        `json:"private_notes"`
	CreatedOn    time.Time   `json:"created_on"`
	Details      []detailRow `json:"details"`
}

func (j journalRow) toDomain() domain.Journal {
	journal := domain.Journal{
		ID:           j.ID,
		User:         j.User.toDomain(),
		Notes:        j.Notes,
		PrivateNotes: j.PrivateNotes,
		CreatedOn:    j.CreatedOn.UTC(),
	}
	for _, d := range j.Details {
		journal.Details = append(journal.Details, domain.JournalDetail{
			Property: d.Property, Name: d.Name, OldValue: d.OldValue, NewValue: d.NewValue,
		})
	}
	return journal
}

// detailRow - изменение поля; старое и новое значения бывают null.
type detailRow struct {
	Property string `json:"property"`
	Name     string `json:"name"`
	OldValue string `json:"old_value"`
	NewValue string `json:"new_value"`
}
