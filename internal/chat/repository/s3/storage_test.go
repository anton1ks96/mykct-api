package s3

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	pkgs3 "github.com/anton1ks96/mykct-api/pkg/s3"
	"github.com/google/uuid"
)

// Переменные живого S3 для теста. Без TEST_S3_ENDPOINT тест пропускается.
//
//	TEST_S3_ENDPOINT=localhost:9000 TEST_S3_ACCESS_KEY=... TEST_S3_SECRET_KEY=... go test ./...
const (
	endpointEnv  = "TEST_S3_ENDPOINT"
	accessKeyEnv = "TEST_S3_ACCESS_KEY"
	secretKeyEnv = "TEST_S3_SECRET_KEY"
	testBucket   = "mykct-chat-test"
)

// newStorage поднимает хранилище на тестовом бакете живого S3.
func newStorage(t *testing.T) *Storage {
	t.Helper()

	endpoint := os.Getenv(endpointEnv)
	if endpoint == "" {
		t.Skipf("%s is not set, skipping storage test", endpointEnv)
	}
	logger.Init("s3test", "error", false)

	clients, err := pkgs3.NewClients(config.S3Config{
		Endpoint:  endpoint,
		PublicURL: "http://" + endpoint,
		AccessKey: os.Getenv(accessKeyEnv),
		SecretKey: os.Getenv(secretKeyEnv),
		Bucket:    testBucket,
		Region:    "us-east-1",
	})
	if err != nil {
		t.Fatalf("NewClients() returned error: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := clients.EnsureBucket(ctx, "us-east-1", "upload/"); err != nil {
		t.Fatalf("EnsureBucket() returned error: %v", err)
	}

	rules, err := clients.Internal.GetBucketLifecycle(ctx, testBucket)
	if err != nil || len(rules.Rules) != 1 || rules.Rules[0].RuleFilter.Prefix != "upload/" ||
		rules.Rules[0].Expiration.Days != 1 {
		t.Fatalf("bucket lifecycle = %+v, %v; want upload/ expiring in a day", rules, err)
	}

	return NewStorage(clients)
}

// upload шлёт файл по форме presigned POST, подменяя поля из override, и
// возвращает статус хранилища.
func upload(t *testing.T, form *domain.UploadForm, content []byte, override map[string]string) int {
	t.Helper()

	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	for key, value := range form.Fields {
		if v, ok := override[key]; ok {
			value = v
		}
		if err := w.WriteField(key, value); err != nil {
			t.Fatalf("write field: %v", err)
		}
	}
	part, err := w.CreateFormFile("file", "photo.jpg")
	if err != nil {
		t.Fatalf("create file part: %v", err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatalf("write file part: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close form: %v", err)
	}

	resp, err := http.Post(form.URL, w.FormDataContentType(), &body)
	if err != nil {
		t.Fatalf("post upload: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)

	return resp.StatusCode
}

// TestUploadPolicyAndDownload - форма пускает только заявленные размер и тип,
// файл переезжает в постоянный ключ, ссылка отдаёт его с заданными заголовками.
func TestUploadPolicyAndDownload(t *testing.T) {
	storage := newStorage(t)
	ctx := context.Background()

	key := "upload/test/" + uuid.NewString()
	content := []byte("jpeg!")
	form, err := storage.PresignUpload(ctx, key, "image/jpeg", int64(len(content)), time.Now().Add(5*time.Minute))
	if err != nil {
		t.Fatalf("PresignUpload() returned error: %v", err)
	}

	for name, tc := range map[string]struct {
		content  []byte
		override map[string]string
	}{
		"байт больше": {content: []byte("jpeg!!")},
		"байт меньше": {content: []byte("jpeg")},
		"другой тип":  {content: content, override: map[string]string{"Content-Type": "text/html"}},
		"другой ключ": {content: content, override: map[string]string{"key": "chat/test/forged"}},
	} {
		if status := upload(t, form, tc.content, tc.override); status < 400 {
			t.Errorf("%s: upload status %d, want rejection", name, status)
		}
	}

	if status := upload(t, form, content, nil); status != http.StatusNoContent {
		t.Fatalf("upload status %d, want 204", status)
	}
	if size, err := storage.Size(ctx, key); err != nil || size != int64(len(content)) {
		t.Fatalf("Size() = %d, %v; want %d", size, err, len(content))
	}

	final := "chat/test/" + uuid.NewString()
	if err := storage.Copy(ctx, key, final); err != nil {
		t.Fatalf("Copy() returned error: %v", err)
	}
	if size, err := storage.Size(ctx, key); err != nil || size != int64(len(content)) {
		t.Errorf("upload key after Copy() = %d, %v; want it kept until marked", size, err)
	}
	if err := storage.Copy(ctx, "upload/test/missing", final); !errors.Is(err, domain.ErrAttachmentNotUploaded) {
		t.Errorf("Copy() of a missing key = %v, want ErrAttachmentNotUploaded", err)
	}

	url, err := storage.PresignDownload(ctx, final, "image/jpeg", `inline; filename*=UTF-8''%D1%84.jpg`, time.Minute)
	if err != nil {
		t.Fatalf("PresignDownload() returned error: %v", err)
	}
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(got, content) {
		t.Fatalf("download = %d %q, want 200 %q", resp.StatusCode, got, content)
	}
	if ct, cd := resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition"); ct != "image/jpeg" ||
		cd != `inline; filename*=UTF-8''%D1%84.jpg` {
		t.Errorf("download headers: Content-Type %q, Content-Disposition %q", ct, cd)
	}

	if err := storage.Remove(ctx, []string{final, key, "chat/test/missing"}); err != nil {
		t.Fatalf("Remove() returned error: %v", err)
	}
	if _, err := storage.Size(ctx, final); !errors.Is(err, domain.ErrAttachmentNotUploaded) {
		t.Errorf("Size() after Remove() = %v, want ErrAttachmentNotUploaded", err)
	}
}
