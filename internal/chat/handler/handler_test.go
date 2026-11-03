package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anton1ks96/mykct-api/internal/auth/authctx"
	authdomain "github.com/anton1ks96/mykct-api/internal/auth/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/hub"
	"github.com/anton1ks96/mykct-api/internal/chat/service"
	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/anton1ks96/mykct-api/internal/platform/httpapi"
	"github.com/anton1ks96/mykct-api/internal/platform/router/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// apiEngine собирает маршруты чатов для студента-участника одного чата. Хранилища
// нет: запросы, которые до него доходят, здесь не проверяются.
func apiEngine(t *testing.T) (*gin.Engine, *streamMessages, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	chatID := uuid.New()
	messages := &streamMessages{}
	cfg := config.ChatConfig{Enabled: true, MessageMaxLength: 100, StreamsPerUser: 5, MaxFileBytes: 10 << 20}
	svc := service.NewService(&streamChats{chat: chatID}, messages, streamAttachments{}, nil, hub.New(8, 5), nil, cfg)
	auth := func(c *gin.Context) {
		authctx.Set(c, &authdomain.UserExtended{ID: "i25s0001", Username: "Студент", Role: authdomain.RoleStudent,
			AcademicGroup: "ИТ25-11"})
	}
	h := NewHandler(svc, auth, middleware.NewRateLimiter(config.RateLimitConfig{}), cfg, StreamOptions{})

	engine := gin.New()
	h.Init(engine.Group("/api/mykct/v1"))

	return engine, messages, "/api/mykct/v1/chats/" + chatID.String()
}

// serve выполняет запрос и разбирает ответ об ошибке.
func serve(t *testing.T, engine *gin.Engine, method, path, body string) (int, httpapi.APIError) {
	t.Helper()

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	var apiErr httpapi.APIError
	if w.Code >= http.StatusBadRequest {
		if err := json.Unmarshal(w.Body.Bytes(), &apiErr); err != nil {
			t.Fatalf("%s %s: error body %q: %v", method, path, w.Body.String(), err)
		}
	}
	return w.Code, apiErr
}

// TestErrorDetails - отказ называет поле, а «не найдено» - то, что искали.
func TestErrorDetails(t *testing.T) {
	engine, _, base := apiEngine(t)
	attID := uuid.NewString()

	for _, tc := range []struct {
		method, path, body string
		status             int
		code, field, text  string // field - ключ в details, text - часть message
	}{
		{http.MethodGet, base + "/messages?before_seq=0", "", 400, httpapi.CodeValidationError, "before_seq", ""},
		{http.MethodGet, base + "/messages?limit=abc", "", 400, httpapi.CodeValidationError, "limit", ""},
		{http.MethodGet, base + "/messages?after_seq=1&before_seq=5", "", 400, httpapi.CodeValidationError, "after_seq", ""},
		{http.MethodPost, base + "/attachments", `{"name":"a.jpg","size":"10"}`, 400, httpapi.CodeValidationError, "size", ""},
		{http.MethodPost, base + "/attachments", `{"name":"` + strings.Repeat("я", 256) + `.jpg","size":10}`,
			400, httpapi.CodeValidationError, "name", ""},
		{http.MethodPost, base + "/attachments", `{"name":"a.jpg","size":10,"thumb":"iVBORw0K"}`,
			400, httpapi.CodeValidationError, "thumb", ""},
		{http.MethodPost, base + "/messages", `{"client_id":"` + uuid.NewString() + `","content":"a\u0000b"}`,
			400, httpapi.CodeValidationError, "content", ""},
		{http.MethodPost, base + "/messages", `{"client_id":"` + uuid.NewString() + `","attachment_ids":["` + attID + `"]}`,
			409, CodeAttachmentNotUploaded, "attachment_ids", "1"},
		{http.MethodDelete, base + "/messages/abc", "", 404, CodeMessageNotFound, "", "abc"},
		{http.MethodGet, "/api/mykct/v1/chats/xyz/messages", "", 404, CodeChatNotFound, "", "xyz"},
	} {
		status, apiErr := serve(t, engine, tc.method, tc.path, tc.body)

		if status != tc.status || apiErr.Code != tc.code {
			t.Errorf("%s %s: %d %+v, want %d %s", tc.method, tc.path, status, apiErr, tc.status, tc.code)
			continue
		}
		if tc.field != "" && apiErr.Details[tc.field] == "" {
			t.Errorf("%s %s: details %v, want %s", tc.method, tc.path, apiErr.Details, tc.field)
		}
		if tc.text != "" && !strings.Contains(apiErr.Message, tc.text) {
			t.Errorf("%s %s: message %q, want it to name %q", tc.method, tc.path, apiErr.Message, tc.text)
		}
	}

	// 409 перечисляет незагруженные вложения
	_, apiErr := serve(t, engine, http.MethodPost, base+"/messages",
		`{"client_id":"`+uuid.NewString()+`","attachment_ids":["`+strings.ToUpper(attID)+`"]}`)
	if apiErr.Details["attachment_ids"] != attID {
		t.Errorf("not uploaded details = %v, want %s", apiErr.Details, attID)
	}
}

// TestAfterSeqZero - after_seq=0 - история с начала, а не последняя страница.
func TestAfterSeqZero(t *testing.T) {
	engine, messages, base := apiEngine(t)

	if status, apiErr := serve(t, engine, http.MethodGet, base+"/messages?after_seq=0&limit=2", ""); status != http.StatusOK {
		t.Fatalf("status %d %+v, want 200", status, apiErr)
	}
	if q := messages.query; q.AfterSeq == nil || *q.AfterSeq != 0 || q.Limit != 2 {
		t.Errorf("query = %+v, want after_seq 0 and limit 2", q)
	}

	if status, _ := serve(t, engine, http.MethodGet, base+"/messages", ""); status != http.StatusOK || messages.query.AfterSeq != nil {
		t.Errorf("query without bounds = %+v, want latest page", messages.query)
	}
}
