package handler

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/platform/httpapi"
	"github.com/gin-gonic/gin"
)

// maxStreamLifetime - срок потока, если у токена почему-то нет exp.
const maxStreamLifetime = time.Hour

// pingFrame - heartbeat SSE: комментарий, клиент его пропускает, а по тишине
// дольше таймаута чтения понимает, что поток мёртв.
var pingFrame = []byte(": ping\n\n")

// StreamOptions - настройки потока событий.
type StreamOptions struct {
	PingInterval time.Duration   // Как часто слать heartbeat
	WriteTimeout time.Duration   // Срок одной записи в поток
	Shutdown     <-chan struct{} // Закрывается при остановке сервиса: srv.Shutdown ждёт открытые потоки
}

// cursorResponse - последний номер сообщения чата.
type cursorResponse struct {
	ID      string `json:"id"`
	LastSeq int64  `json:"last_seq"`
}

// readyResponse - первое событие потока: по нему клиент видит, отстал ли он.
type readyResponse struct {
	Chats []cursorResponse `json:"chats"`
}

// seqEventResponse - событие об одном номере: удаление или прочтение.
type seqEventResponse struct {
	ChatID string `json:"chat_id"`
	Seq    int64  `json:"seq"`
}

// stream держит поток событий SSE для чатов пользователя до истечения токена,
// выбивания хабом, обрыва клиентом или остановки сервиса.
func (h *Handler) stream(c *gin.Context) {
	v := viewer(c)
	ctx := c.Request.Context()

	// Глобальный WriteTimeout отсчитывается от начала запроса и оборвал бы
	// поток на первой же записи после него, поэтому срок сдвигается на каждую
	// запись. Read deadline net/http снимает сам перед вызовом хендлера
	rc := http.NewResponseController(c.Writer)
	if err := rc.SetWriteDeadline(h.writeDeadline()); err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, httpapi.InternalError())
		return
	}
	// После выхода net/http дописывает последний chunk: со сроком от давней записи
	// он не уйдёт, и клиент увидит обрыв вместо штатного конца потока
	defer func() { _ = rc.SetWriteDeadline(h.writeDeadline()) }()

	sub, cursors, err := h.service.Subscribe(ctx, v)
	if err != nil {
		h.abortWithDomainError(c, err)
		return
	}
	defer h.service.Unsubscribe(sub)

	lifetime := maxStreamLifetime
	if !v.TokenExpiresAt.IsZero() {
		lifetime = time.Until(v.TokenExpiresAt)
	}
	expired := time.NewTimer(lifetime)
	defer expired.Stop()

	ping := time.NewTicker(h.streamOpts.PingInterval)
	defer ping.Stop()

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-store")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	write := func(frame []byte) bool {
		_ = rc.SetWriteDeadline(h.writeDeadline())
		if _, err := c.Writer.Write(frame); err != nil {
			return false
		}
		c.Writer.Flush()
		return true
	}

	if !write(readyFrame(cursors)) {
		return
	}

	// У gin c.Done() без ContextWithFallback - nil, ждём контекст запроса
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.streamOpts.Shutdown:
			return
		case <-expired.C:
			return
		case <-sub.Done():
			return
		case <-ping.C:
			if !write(pingFrame) {
				return
			}
		case ev := <-sub.Events():
			if !write(eventFrame(ev)) {
				return
			}
		}
	}
}

// writeDeadline - срок следующей записи в поток. Без WriteTimeout срока нет, как
// и у net/http, а не «уже истёк».
func (h *Handler) writeDeadline() time.Time {
	if h.streamOpts.WriteTimeout <= 0 {
		return time.Time{}
	}
	return time.Now().Add(h.streamOpts.WriteTimeout)
}

// readyFrame собирает событие ready с последними номерами чатов.
func readyFrame(cursors []domain.ChatCursor) []byte {
	resp := readyResponse{Chats: make([]cursorResponse, 0, len(cursors))}
	for _, cursor := range cursors {
		resp.Chats = append(resp.Chats, cursorResponse{ID: cursor.ChatID.String(), LastSeq: cursor.LastSeq})
	}

	return frame("ready", resp)
}

// eventFrame собирает кадр SSE из события чата.
func eventFrame(ev domain.Event) []byte {
	if ev.Type == domain.EventMessage {
		return frame(ev.Type, newMessageResponse(ev.Message))
	}
	return frame(ev.Type, seqEventResponse{ChatID: ev.ChatID.String(), Seq: ev.Seq})
}

// frame - кадр SSE: имя события и JSON одной строкой. Ответы здесь - свои
// структуры без каналов и функций, Marshal на них не падает.
func frame(event string, payload any) []byte {
	data, _ := json.Marshal(payload)
	return []byte("event: " + event + "\ndata: " + string(data) + "\n\n")
}
