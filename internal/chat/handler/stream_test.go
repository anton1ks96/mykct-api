package handler

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/auth/authctx"
	authdomain "github.com/anton1ks96/mykct-api/internal/auth/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/hub"
	"github.com/anton1ks96/mykct-api/internal/chat/service"
	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/anton1ks96/mykct-api/internal/platform/router/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// streamChats - один чат группы, в котором пользователь участник.
type streamChats struct {
	chat uuid.UUID
}

func (s *streamChats) SyncMembers(context.Context, *domain.MemberSync) (domain.SyncResult, error) {
	return domain.SyncResult{Applied: true}, nil
}

func (s *streamChats) ListByMember(context.Context, string) ([]domain.ChatSummary, error) {
	return nil, nil
}

func (s *streamChats) ListAll(context.Context) ([]domain.ChatSummary, error) {
	return nil, nil
}

func (s *streamChats) FindAccess(context.Context, uuid.UUID, string) (*domain.ChatAccess, error) {
	return &domain.ChatAccess{
		Chat:   domain.Chat{ID: s.chat, Kind: domain.KindGroup, WritePolicy: domain.WriteMembers},
		Member: true,
	}, nil
}

func (s *streamChats) MemberIDs(context.Context, uuid.UUID) ([]string, error) {
	return nil, nil
}

func (s *streamChats) Members(context.Context, uuid.UUID) ([]domain.Member, error) {
	return nil, nil
}

func (s *streamChats) MarkRead(context.Context, uuid.UUID, string, int64) (int64, bool, error) {
	return 0, false, nil
}

func (s *streamChats) Cursors(context.Context, string, bool) ([]domain.ChatCursor, error) {
	return []domain.ChatCursor{{ChatID: s.chat, LastSeq: 0}}, nil
}

// streamMessages нумерует сообщения подряд и запоминает запрос истории.
type streamMessages struct {
	seq   int64
	query domain.MessageQuery
}

func (s *streamMessages) Create(_ context.Context, msg *domain.Message, _ []uuid.UUID) (*domain.Message, bool, error) {
	s.seq++
	created := *msg
	created.Seq = s.seq
	return &created, true, nil
}

func (s *streamMessages) FindByClientID(context.Context, uuid.UUID, string, uuid.UUID) (*domain.Message, error) {
	return nil, domain.ErrMessageNotFound
}

// streamAttachments - вложений в тесте потока нет.
type streamAttachments struct{}

func (streamAttachments) Reserve(context.Context, *domain.Attachment, domain.Quota, time.Time) error {
	return nil
}

func (streamAttachments) FindUnbound(context.Context, uuid.UUID, string, []uuid.UUID, time.Time) ([]domain.Attachment, error) {
	return nil, nil
}

func (streamAttachments) MarkReady(context.Context, uuid.UUID, string) error { return nil }

func (streamAttachments) SetStorageKey(context.Context, uuid.UUID, string) error { return nil }

func (streamAttachments) ByMessages(context.Context, []domain.MessageKey) ([]domain.Attachment, error) {
	return nil, nil
}

func (streamAttachments) ListExpired(context.Context, time.Time, int) ([]domain.Attachment, error) {
	return nil, nil
}

func (streamAttachments) DeleteExpired(context.Context, []uuid.UUID, time.Time) (int64, error) {
	return 0, nil
}

func (s *streamMessages) List(_ context.Context, _ uuid.UUID, q domain.MessageQuery) (*domain.MessagePage, error) {
	s.query = q
	return &domain.MessagePage{}, nil
}

func (s *streamMessages) MarkDeleted(context.Context, uuid.UUID, int64, string, time.Time) (bool, error) {
	return true, nil
}

// streamServer поднимает настоящий http.Server с таймаутами timeout вокруг
// маршрутов чатов. Токен студента живёт tokenTTL, ping - раз в ping.
func streamServer(t *testing.T, tokenTTL, timeout, ping time.Duration) (*httptest.Server, *service.Service, uuid.UUID, chan struct{}) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	chatID := uuid.New()
	cfg := config.ChatConfig{Enabled: true, MessageMaxLength: 100, StreamsPerUser: 5}
	svc := service.NewService(&streamChats{chat: chatID}, &streamMessages{}, streamAttachments{}, nil, hub.New(8, 5), nil, cfg)

	auth := func(c *gin.Context) {
		authctx.Set(c, &authdomain.UserExtended{
			ID:            "i25s0001",
			Username:      "Студент",
			Role:          authdomain.RoleStudent,
			AcademicGroup: "ИТ25-11",
			ExpiresAt:     time.Now().Add(tokenTTL),
		})
	}

	shutdown := make(chan struct{})
	h := NewHandler(svc, auth, middleware.NewRateLimiter(config.RateLimitConfig{}), cfg, StreamOptions{
		PingInterval: ping,
		WriteTimeout: timeout,
		Shutdown:     shutdown,
	})

	engine := gin.New()
	h.Init(engine.Group("/api/mykct/v1"))

	srv := httptest.NewUnstartedServer(engine)
	srv.Config.ReadTimeout = timeout
	srv.Config.WriteTimeout = timeout
	srv.Start()
	t.Cleanup(srv.Close)

	return srv, svc, chatID, shutdown
}

// openStream открывает поток и отдаёт его строки в канал; канал закрывается
// с концом потока.
func openStream(t *testing.T, srv *httptest.Server) <-chan string {
	t.Helper()

	resp, err := http.Get(srv.URL + "/api/mykct/v1/chats/stream")
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })

	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream status %d, content type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()

	return lines
}

// waitLine ждёт строку с префиксом и возвращает её.
func waitLine(t *testing.T, lines <-chan string, prefix string, timeout time.Duration) string {
	t.Helper()

	deadline := time.After(timeout)
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("stream closed while waiting for %q", prefix)
			}
			if strings.HasPrefix(line, prefix) {
				return line
			}
		case <-deadline:
			t.Fatalf("no %q within %v", prefix, timeout)
		}
	}
}

// waitClosed ждёт конца потока.
func waitClosed(t *testing.T, lines <-chan string, timeout time.Duration) {
	t.Helper()

	deadline := time.After(timeout)
	for {
		select {
		case _, ok := <-lines:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatalf("stream still open after %v", timeout)
		}
	}
}

// TestStreamOutlivesServerTimeouts - поток живёт дольше ReadTimeout и
// WriteTimeout сервера, шлёт ready, ping и сообщения, а закрывается остановкой
// сервиса.
func TestStreamOutlivesServerTimeouts(t *testing.T) {
	srv, svc, chatID, shutdown := streamServer(t, time.Hour, 200*time.Millisecond, 50*time.Millisecond)
	lines := openStream(t, srv)

	ready := waitLine(t, lines, "data: ", time.Second)
	if !strings.Contains(ready, chatID.String()) {
		t.Fatalf("ready = %q, want chat cursor", ready)
	}

	// Втрое дольше таймаутов сервера
	time.Sleep(600 * time.Millisecond)
	waitLine(t, lines, ": ping", time.Second)

	viewer := &service.Viewer{ID: "i25s0002", Name: "Другой", Role: authdomain.RoleStudent, Student: true}
	if _, err := svc.SendMessage(context.Background(), viewer, service.SendMessageInput{
		ChatID:   chatID,
		ClientID: uuid.New(),
		Content:  "привет",
	}); err != nil {
		t.Fatalf("SendMessage() returned error: %v", err)
	}

	waitLine(t, lines, "event: message", time.Second)
	if data := waitLine(t, lines, "data: ", time.Second); !strings.Contains(data, `"content":"привет"`) {
		t.Fatalf("message data = %q", data)
	}

	close(shutdown)
	waitClosed(t, lines, time.Second)
}

// TestStreamClosesAtTokenExpiry - поток закрывается к истечению access-токена:
// дальше клиент переподключается со свежим.
func TestStreamClosesAtTokenExpiry(t *testing.T) {
	srv, _, _, _ := streamServer(t, 300*time.Millisecond, 200*time.Millisecond, 50*time.Millisecond)
	lines := openStream(t, srv)

	waitLine(t, lines, "event: ready", time.Second)
	waitClosed(t, lines, 2*time.Second)
}

// TestStreamWithoutWriteTimeout - HTTP_WRITE_TIMEOUT=0 значит «без срока», как
// у net/http: поток не рвётся на первой записи.
func TestStreamWithoutWriteTimeout(t *testing.T) {
	srv, _, _, _ := streamServer(t, time.Hour, 0, 50*time.Millisecond)
	lines := openStream(t, srv)

	waitLine(t, lines, "event: ready", time.Second)
	waitLine(t, lines, ": ping", time.Second)
}

// TestStreamEndsCleanly - закрытый сервером поток завершается целиком, а не
// обрывом соединения, даже когда срок последней записи давно истёк: иначе
// клиент видит сетевую ошибку там, где штатно закрылся поток.
func TestStreamEndsCleanly(t *testing.T) {
	srv, _, _, shutdown := streamServer(t, time.Hour, 50*time.Millisecond, time.Hour)

	resp, err := http.Get(srv.URL + "/api/mykct/v1/chats/stream")
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	defer resp.Body.Close()

	body := bufio.NewReader(resp.Body)
	if line, err := body.ReadString('\n'); err != nil || line != "event: ready\n" {
		t.Fatalf("first line = %q, %v", line, err)
	}

	// Ping не будет, срок записи после ready истёк втрое
	time.Sleep(150 * time.Millisecond)
	close(shutdown)

	if _, err := io.ReadAll(body); err != nil {
		t.Errorf("stream ended with %v, want a clean end", err)
	}
}
