package domain

import "time"

// Ref - ссылка на объект Redmine: пользователя, группу, проект, трекер, приоритет.
type Ref struct {
	ID   int64
	Name string
}

// Status - статус задачи. В Redmine колледжа «Done» не закрыт, закрыт только «Archive».
type Status struct {
	ID       int64
	Name     string
	IsClosed bool
}

// Issue - задача Redmine. Вложения, журналы и разрешённые статусы заполнены
// только в карточке.
type Issue struct {
	ID              int64
	Project         Ref
	Tracker         Ref
	Status          Status
	Priority        Ref
	Subject         string
	Description     string
	Author          Ref
	AssignedTo      *Ref   // nil - без исполнителя
	StartDate       string // YYYY-MM-DD или пусто
	DueDate         string // YYYY-MM-DD или пусто
	DoneRatio       int
	Overdue         bool // Срок прошёл, а задача не закрыта и не в статусе, где срок не важен
	CreatedOn       time.Time
	UpdatedOn       time.Time
	Attachments     []Attachment
	Journals        []Journal
	AllowedStatuses []Status
}

// AssignedToID - id исполнителя или 0.
func (i *Issue) AssignedToID() int64 {
	if i.AssignedTo == nil {
		return 0
	}
	return i.AssignedTo.ID
}

// Attachment - сведения о прикреплённом файле.
type Attachment struct {
	ID          int64
	Filename    string
	Filesize    int64
	ContentType string
	Author      Ref
	CreatedOn   time.Time
}

// Journal - запись истории задачи: комментарий и/или изменения полей.
type Journal struct {
	ID           int64
	User         Ref
	Notes        string
	PrivateNotes bool
	CreatedOn    time.Time
	Details      []JournalDetail
}

// JournalDetail - изменение одного поля в записи истории.
type JournalDetail struct {
	Property string // attr, relation, attachment, cf
	Name     string // для attr - имя поля: status_id, assigned_to_id, ...
	OldValue string
	NewValue string
}

// Detail возвращает изменение поля name (property attr) из записи.
func (j *Journal) Detail(name string) (JournalDetail, bool) {
	for _, d := range j.Details {
		if d.Property == "attr" && d.Name == name {
			return d, true
		}
	}
	return JournalDetail{}, false
}

// ChangesFields сообщает, меняла ли запись поля задачи (а не только связи и файлы).
func (j *Journal) ChangesFields() bool {
	for _, d := range j.Details {
		if d.Property == "attr" || d.Property == "cf" {
			return true
		}
	}
	return false
}

// IssueQuery - фильтры списка задач. Кто (AssignedTo, Author, UpdatedBy) -
// "me" или числовой id Redmine; пусто - без фильтра.
type IssueQuery struct {
	AssignedTo   string
	Author       string
	UpdatedBy    string
	ProjectID    int64     // 0 - все видимые проекты
	Status       string    // open, closed или * (все)
	UpdatedSince time.Time // updated_on >= ; нулевое - без фильтра
	DueDate      string    // YYYY-MM-DD; пусто - без фильтра
	SortAsc      bool      // по updated_on: true - старые сначала
	Offset       int
	Limit        int
}

// IssuePage - страница списка задач.
type IssuePage struct {
	Issues     []Issue
	Total      int
	ServerTime time.Time // Часы Redmine по заголовку Date ответа
}

// NewIssue - данные новой задачи. Нулевые поля не передаются.
type NewIssue struct {
	ProjectID    int64
	TrackerID    int64
	Subject      string
	Description  string
	AssignedToID int64
	DueDate      string
}

// IssueUpdate - изменение задачи. nil - поле не меняется; AssignedToID 0 -
// снять исполнителя; пустые Notes - без комментария.
type IssueUpdate struct {
	StatusID     *int64
	Description  *string
	AssignedToID *int64
	Notes        string
}

// User - пользователь Redmine, от имени которого идут запросы.
type User struct {
	ID          int64
	Login       string
	Name        string
	APIKey      string
	Memberships []Membership
}

// Membership - участие пользователя в проекте.
type Membership struct {
	Project Ref
	Roles   []Ref
}

// Project - проект с трекерами и участниками для выбора исполнителя.
type Project struct {
	ID       int64
	Name     string
	Trackers []Ref
	Members  []Ref // только пользователи, без групп
}
