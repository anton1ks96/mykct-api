package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/hub"
	"github.com/google/uuid"
)

// attachmentsStub хранит вложения в памяти.
type attachmentsStub struct {
	reserved []*domain.Attachment
	quota    domain.Quota
	unbound  []domain.Attachment
	ready    map[uuid.UUID]string
	markErr  error // Ответ MarkReady вместо отметки
	bound    []domain.Attachment
	expired  []domain.Attachment
	deleted  []uuid.UUID
	keys     map[uuid.UUID]string // Новые ключи переехавших файлов
}

func (s *attachmentsStub) Reserve(_ context.Context, att *domain.Attachment, quota domain.Quota, _ time.Time) error {
	s.reserved = append(s.reserved, att)
	s.quota = quota
	return nil
}

func (s *attachmentsStub) FindUnbound(_ context.Context, _ uuid.UUID, _ string, ids []uuid.UUID, _ time.Time) ([]domain.Attachment, error) {
	var found []domain.Attachment
	for _, att := range s.unbound {
		if slices.Contains(ids, att.ID) {
			found = append(found, att)
		}
	}
	return found, nil
}

func (s *attachmentsStub) MarkReady(_ context.Context, id uuid.UUID, storageKey string) error {
	if s.markErr != nil {
		return s.markErr
	}
	if s.ready == nil {
		s.ready = make(map[uuid.UUID]string)
	}
	s.ready[id] = storageKey
	return nil
}

func (s *attachmentsStub) SetStorageKey(_ context.Context, id uuid.UUID, storageKey string) error {
	if s.keys == nil {
		s.keys = make(map[uuid.UUID]string)
	}
	s.keys[id] = storageKey
	return nil
}

func (s *attachmentsStub) ByMessages(context.Context, []domain.MessageKey) ([]domain.Attachment, error) {
	return s.bound, nil
}

func (s *attachmentsStub) ListExpired(context.Context, time.Time, int) ([]domain.Attachment, error) {
	return s.expired, nil
}

func (s *attachmentsStub) DeleteExpired(_ context.Context, ids []uuid.UUID, _ time.Time) (int64, error) {
	s.deleted = append(s.deleted, ids...)
	return int64(len(ids)), nil
}

// storageStub - хранилище в памяти: размеры загруженных объектов и что с ними делали.
type storageStub struct {
	sizes     map[string]int64
	copied    map[string]string
	removed   []string
	removeErr error // Ответ Remove вместо удаления
}

func (s *storageStub) PresignUpload(_ context.Context, key, mime string, _ int64, expiresAt time.Time) (*domain.UploadForm, error) {
	return &domain.UploadForm{
		URL:       "http://s3.test/mykct-chat",
		Fields:    map[string]string{"key": key, "Content-Type": mime},
		ExpiresAt: expiresAt,
	}, nil
}

func (s *storageStub) Size(_ context.Context, key string) (int64, error) {
	size, ok := s.sizes[key]
	if !ok {
		return 0, domain.ErrAttachmentNotUploaded
	}
	return size, nil
}

func (s *storageStub) Copy(_ context.Context, from, to string) error {
	if s.copied == nil {
		s.copied = make(map[string]string)
	}
	s.copied[from] = to
	return nil
}

func (s *storageStub) PresignDownload(_ context.Context, key, _, disposition string, _ time.Duration) (string, error) {
	return "http://s3.test/" + key + "?disposition=" + disposition, nil
}

func (s *storageStub) Remove(_ context.Context, keys []string) error {
	if s.removeErr != nil {
		return s.removeErr
	}
	s.removed = append(s.removed, keys...)
	return nil
}

// mediaService собирает сервис с заглушками вложений и чатом группы.
func mediaService(access *domain.ChatAccess) (*Service, *messagesStub, *attachmentsStub, *storageStub) {
	messages, atts, storage := &messagesStub{}, &attachmentsStub{}, &storageStub{}
	svc := NewService(&chatsStub{access: access}, messages, atts, storage, hub.New(8, 5), nil, testConfig)
	return svc, messages, atts, storage
}

// TestCreateAttachmentValidation - имя, тип по расширению, размер и превью
// проверяются до чата и квоты.
func TestCreateAttachmentValidation(t *testing.T) {
	jpegThumb := append([]byte{0xFF, 0xD8, 0xFF}, make([]byte, 4093)...)
	for _, tc := range []struct {
		name  string
		in    CreateAttachmentInput
		want  error
		field string // Поле в ответе для ErrInvalidAttachment
	}{
		{"exe", CreateAttachmentInput{Name: "virus.exe", Size: 10}, domain.ErrAttachmentTypeNotAllowed, ""},
		{"svg", CreateAttachmentInput{Name: "logo.svg", Size: 10}, domain.ErrAttachmentTypeNotAllowed, ""},
		{"без расширения", CreateAttachmentInput{Name: "README", Size: 10}, domain.ErrAttachmentTypeNotAllowed, ""},
		{"больше лимита", CreateAttachmentInput{Name: "video.mp4", Size: 10<<20 + 1}, domain.ErrAttachmentTooLarge, ""},
		{"пустой", CreateAttachmentInput{Name: "a.jpg", Size: 0}, domain.ErrInvalidAttachment, "size"},
		{"путь в имени", CreateAttachmentInput{Name: "../a.jpg", Size: 10}, domain.ErrInvalidAttachment, "name"},
		{"управляющий символ", CreateAttachmentInput{Name: "a\n.jpg", Size: 10}, domain.ErrInvalidAttachment, "name"},
		{"смена направления", CreateAttachmentInput{Name: "report\u202Efdp.zip", Size: 10}, domain.ErrInvalidAttachment, "name"},
		{"большое превью", CreateAttachmentInput{Name: "a.jpg", Size: 10, Thumb: append(jpegThumb, 0)}, domain.ErrInvalidAttachment, "thumb"},
		{"превью не JPEG", CreateAttachmentInput{Name: "a.jpg", Size: 10, Thumb: []byte("\x89PNG")}, domain.ErrInvalidAttachment, "thumb"},
		{"отрицательная ширина", CreateAttachmentInput{Name: "a.jpg", Size: 10, Width: -1}, domain.ErrInvalidAttachment, "width"},
		{"превью 4 КБ", CreateAttachmentInput{Name: "a.jpg", Size: 10, Thumb: jpegThumb}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _, atts, _ := mediaService(chatAccess(domain.WriteMembers, true))

			_, err := svc.CreateAttachment(context.Background(), student(), tc.in)
			if !errors.Is(err, tc.want) {
				t.Fatalf("CreateAttachment() error = %v, want %v", err, tc.want)
			}
			var fieldErr *domain.AttachmentFieldError
			if tc.field != "" && (!errors.As(err, &fieldErr) || fieldErr.Field != tc.field) {
				t.Errorf("CreateAttachment() error = %v, want field %s", err, tc.field)
			}
			if tc.want == nil {
				return
			}
			if len(atts.reserved) != 0 {
				t.Errorf("rejected attachment was reserved")
			}
		})
	}
}

// TestCreateAttachmentReserves - MIME и ключ ставит сервер, квота у студента
// из настроек, у персонала её нет, в канал курса студент не загружает.
func TestCreateAttachmentReserves(t *testing.T) {
	svc, _, atts, _ := mediaService(chatAccess(domain.WriteMembers, true))

	upload, err := svc.CreateAttachment(context.Background(), student(), CreateAttachmentInput{
		Name: " Фото.JPG ", Size: 1000, Width: 1280, Height: 960, Thumb: []byte{0xFF, 0xD8, 0xFF, 0xE0},
	})
	if err != nil {
		t.Fatalf("CreateAttachment() returned error: %v", err)
	}

	att := upload.Attachment
	if att.Name != "Фото.JPG" || att.MIME != "image/jpeg" || att.Kind != domain.AttachmentImage ||
		att.Status != domain.AttachmentPending || !strings.HasPrefix(att.StorageKey, "upload/") {
		t.Errorf("reserved attachment = %+v", att)
	}
	if upload.Form.Fields["key"] != att.StorageKey || upload.Form.Fields["Content-Type"] != "image/jpeg" {
		t.Errorf("upload form = %+v", upload.Form)
	}
	if atts.quota.DayBytes != testConfig.QuotaDayBytes || atts.quota.WeekBytes != testConfig.QuotaWeekBytes {
		t.Errorf("student quota = %+v", atts.quota)
	}

	for _, v := range []*Viewer{admin(), teacher()} {
		if _, err := svc.CreateAttachment(context.Background(), v, CreateAttachmentInput{Name: "a.pdf", Size: 1}); err != nil {
			t.Fatalf("CreateAttachment() by %s returned error: %v", v.Role, err)
		}
		if atts.quota.Limited() {
			t.Errorf("%s quota = %+v, want unlimited", v.Role, atts.quota)
		}
	}

	readOnly, _, _, _ := mediaService(chatAccess(domain.WriteAdmins, true))
	if _, err := readOnly.CreateAttachment(context.Background(), student(), CreateAttachmentInput{Name: "a.pdf", Size: 1}); !errors.Is(err, domain.ErrReadOnly) {
		t.Errorf("CreateAttachment() in course chat error = %v, want ErrReadOnly", err)
	}
}

// pending собирает незагруженное вложение студента в чате.
func pending(chatID uuid.UUID, size int64) domain.Attachment {
	id := uuid.New()
	return domain.Attachment{
		ID:         id,
		ChatID:     chatID,
		UploaderID: "i25s0001",
		Kind:       domain.AttachmentImage,
		MIME:       "image/jpeg",
		Name:       "a.jpg",
		Size:       size,
		StorageKey: uploadKey(chatID, id),
		Status:     domain.AttachmentPending,
	}
}

// TestSendMessageWithAttachment - файл проверяется по размеру, переносится в
// постоянный ключ и прикрепляется; текст с вложением может быть пустым.
func TestSendMessageWithAttachment(t *testing.T) {
	access := chatAccess(domain.WriteMembers, true)
	svc, messages, atts, storage := mediaService(access)
	att := pending(access.ID, 1000)
	atts.unbound = []domain.Attachment{att}
	storage.sizes = map[string]int64{att.StorageKey: 1000}

	if _, err := svc.SendMessage(context.Background(), student(), SendMessageInput{
		ChatID: access.ID, ClientID: uuid.New(), AttachmentIDs: []uuid.UUID{att.ID},
	}); err != nil {
		t.Fatalf("SendMessage() returned error: %v", err)
	}

	final := fileKey(access.ID, att.ID)
	if storage.copied[att.StorageKey] != final || atts.ready[att.ID] != final {
		t.Errorf("attachment was not promoted: copied %v, ready %v", storage.copied, atts.ready)
	}
	if !slices.Equal(storage.removed, []string{att.StorageKey}) {
		t.Errorf("removed = %v, want the upload key after marking", storage.removed)
	}
	if len(messages.attached) != 1 || !slices.Equal(messages.attached[0], []uuid.UUID{att.ID}) {
		t.Errorf("attached = %v", messages.attached)
	}
}

// TestSendMessageAttachmentNotUploaded - незагруженный, другого размера,
// чужой или несуществующий файл не прикрепляется, и сообщение не создаётся.
func TestSendMessageAttachmentNotUploaded(t *testing.T) {
	for _, tc := range []struct {
		name    string
		found   bool  // Вложение нашлось среди неотправленных своих
		size    int64 // Размер объекта в хранилище; 0 - объекта нет
		extraID bool  // Второй id, которого нет вовсе
	}{
		{name: "файла нет в хранилище", found: true},
		{name: "другой размер", found: true, size: 999},
		{name: "чужое или уже отправленное", size: 1000},
		{name: "второго вложения нет", found: true, size: 1000, extraID: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			access := chatAccess(domain.WriteMembers, true)
			svc, messages, atts, storage := mediaService(access)
			att := pending(access.ID, 1000)
			ids := []uuid.UUID{att.ID}

			if tc.found {
				atts.unbound = []domain.Attachment{att}
			}
			if tc.size > 0 {
				storage.sizes = map[string]int64{att.StorageKey: tc.size}
			}
			if tc.extraID {
				ids = append(ids, uuid.New())
			}

			_, err := svc.SendMessage(context.Background(), student(), SendMessageInput{
				ChatID: access.ID, ClientID: uuid.New(), AttachmentIDs: ids,
			})
			var notUploaded *domain.NotUploadedError
			if !errors.As(err, &notUploaded) || !errors.Is(err, domain.ErrAttachmentNotUploaded) {
				t.Fatalf("SendMessage() error = %v, want NotUploadedError", err)
			}

			// Названы ровно незагруженные, а загруженный не перенесён раньше времени
			want := ids
			if tc.extraID {
				want = ids[1:]
			}
			if !slices.Equal(notUploaded.IDs, want) {
				t.Errorf("not uploaded = %v, want %v", notUploaded.IDs, want)
			}
			if len(messages.created) != 0 || len(storage.copied) != 0 {
				t.Errorf("message created %+v, copied %v", messages.created, storage.copied)
			}
		})
	}
}

// TestSendMessageRepeatSkipsAttachments - повтор с тем же client_id отдаёт
// сообщение, не трогая файлы: они уже прикреплены.
func TestSendMessageRepeatSkipsAttachments(t *testing.T) {
	access := chatAccess(domain.WriteMembers, true)
	svc, messages, atts, storage := mediaService(access)
	att := pending(access.ID, 1000)
	atts.unbound = []domain.Attachment{att}
	storage.sizes = map[string]int64{att.StorageKey: 1000}

	in := SendMessageInput{ChatID: access.ID, ClientID: uuid.New(), Content: "фото", AttachmentIDs: []uuid.UUID{att.ID}}
	first, err := svc.SendMessage(context.Background(), student(), in)
	if err != nil {
		t.Fatalf("SendMessage() returned error: %v", err)
	}

	// Вложение уже прикреплено: повторная проверка бы его не нашла
	atts.unbound = nil
	repeat, err := svc.SendMessage(context.Background(), student(), in)
	if err != nil {
		t.Fatalf("repeated SendMessage() returned error: %v", err)
	}
	if repeat.Seq != first.Seq || len(messages.created) != 1 {
		t.Errorf("repeat = seq %d, created %d messages; want seq %d and one message", repeat.Seq, len(messages.created), first.Seq)
	}
}

// TestWithAttachmentsSignsURLs - вложения раскладываются по сообщениям и
// получают ссылки; удалённые сообщения вложений не показывают.
func TestWithAttachmentsSignsURLs(t *testing.T) {
	access := chatAccess(domain.WriteMembers, true)
	svc, _, atts, _ := mediaService(access)
	att := pending(access.ID, 1000)
	att.MessageSeq, att.StorageKey, att.Name = 2, fileKey(access.ID, att.ID), "Отчёт 1.pdf"
	att.Kind, att.MIME = domain.AttachmentFile, "application/pdf"
	atts.bound = []domain.Attachment{att}

	msgs := []*domain.Message{
		{ChatID: access.ID, Seq: 1, DeletedAt: time.Now()},
		{ChatID: access.ID, Seq: 2},
	}
	if err := svc.withAttachments(context.Background(), msgs); err != nil {
		t.Fatalf("withAttachments() returned error: %v", err)
	}

	if len(msgs[0].Attachments) != 0 {
		t.Errorf("deleted message got attachments")
	}
	if len(msgs[1].Attachments) != 1 {
		t.Fatalf("message got %d attachments, want 1", len(msgs[1].Attachments))
	}
	got := msgs[1].Attachments[0]
	if !strings.Contains(got.URL, att.StorageKey) || got.URLExpiresAt.IsZero() {
		t.Errorf("attachment URL = %q, expires %v", got.URL, got.URLExpiresAt)
	}
	if !strings.Contains(got.URL, `attachment; filename="_____ 1.pdf"; filename*=UTF-8''%D0%9E%D1%82%D1%87%D1%91%D1%82%201.pdf`) {
		t.Errorf("content disposition in URL = %q", got.URL)
	}
}

// TestDeleteExpiredRemovesFiles - чистка удаляет файлы, включая залитый заново
// загрузочный, и только потом строки; сбой хранилища строки не трогает.
func TestDeleteExpiredRemovesFiles(t *testing.T) {
	chatID := uuid.New()
	waiting := pending(chatID, 10)
	promoted := pending(chatID, 10)
	promoted.StorageKey, promoted.Status = fileKey(chatID, promoted.ID), domain.AttachmentReady

	svc, _, atts, storage := mediaService(nil)
	atts.expired = []domain.Attachment{waiting, promoted}
	storage.removeErr = errors.New("s3 is down")
	if _, err := svc.DeleteExpired(context.Background()); err == nil || len(atts.deleted) != 0 {
		t.Fatalf("DeleteExpired() with broken storage = %v, deleted rows %v", err, atts.deleted)
	}

	storage.removeErr = nil
	deleted, err := svc.DeleteExpired(context.Background())
	if err != nil {
		t.Fatalf("DeleteExpired() returned error: %v", err)
	}
	wantKeys := []string{waiting.StorageKey, promoted.StorageKey, uploadKey(chatID, promoted.ID)}
	if deleted != 2 || !slices.Equal(storage.removed, wantKeys) || !slices.Equal(atts.deleted, []uuid.UUID{waiting.ID, promoted.ID}) {
		t.Errorf("deleted %d rows %v, removed %v, want keys %v", deleted, atts.deleted, storage.removed, wantKeys)
	}
}

// TestPrepareKeepsUploadUntilMarked - сбой отметки в базе не теряет файл: он
// ещё под загрузочным ключом, и повтор доводит перенос.
func TestPrepareKeepsUploadUntilMarked(t *testing.T) {
	access := chatAccess(domain.WriteMembers, true)
	svc, _, atts, storage := mediaService(access)
	att := pending(access.ID, 1000)
	atts.unbound = []domain.Attachment{att}
	atts.markErr = errors.New("db is down")
	storage.sizes = map[string]int64{att.StorageKey: 1000}
	in := SendMessageInput{ChatID: access.ID, ClientID: uuid.New(), AttachmentIDs: []uuid.UUID{att.ID}}

	if _, err := svc.SendMessage(context.Background(), student(), in); err == nil || len(storage.removed) != 0 {
		t.Fatalf("SendMessage() with failing mark = %v, removed %v", err, storage.removed)
	}

	atts.markErr = nil
	if _, err := svc.SendMessage(context.Background(), student(), in); err != nil {
		t.Fatalf("SendMessage() retry returned error: %v", err)
	}
	if atts.ready[att.ID] != fileKey(access.ID, att.ID) || !slices.Equal(storage.removed, []string{att.StorageKey}) {
		t.Errorf("retry: ready %v, removed %v", atts.ready, storage.removed)
	}
}

// lateMessages находит сообщение не с первого раза: его как раз дописывает
// параллельный запрос с тем же client_id.
type lateMessages struct {
	*messagesStub
	existing *domain.Message
	calls    int
}

func (s *lateMessages) FindByClientID(context.Context, uuid.UUID, string, uuid.UUID) (*domain.Message, error) {
	s.calls++
	if s.calls == 1 {
		return nil, domain.ErrMessageNotFound
	}
	return s.existing, nil
}

// TestSendMessageConcurrentRepeat - вложения уже прикрепил параллельный повтор:
// второй запрос отдаёт его сообщение, а не 409.
func TestSendMessageConcurrentRepeat(t *testing.T) {
	access := chatAccess(domain.WriteMembers, true)
	existing := &domain.Message{ChatID: access.ID, Seq: 4, SenderID: "i25s0001"}
	messages := &lateMessages{messagesStub: &messagesStub{}, existing: existing}
	svc := NewService(&chatsStub{access: access}, messages, &attachmentsStub{}, &storageStub{}, hub.New(8, 5), nil, testConfig)

	msg, err := svc.SendMessage(context.Background(), student(), SendMessageInput{
		ChatID: access.ID, ClientID: uuid.New(), AttachmentIDs: []uuid.UUID{uuid.New()},
	})
	if err != nil || msg.Seq != 4 {
		t.Fatalf("SendMessage() = %+v, %v; want the message of the parallel request", msg, err)
	}
}
