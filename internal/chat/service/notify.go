package service

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	notificationservice "github.com/anton1ks96/mykct-api/internal/notification/service"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

// Push о сообщении: тип в data, канал Android, предел текста и сколько ждать
// FCM на одну рассылку.
const (
	pushChatMessage = "chat_message"
	pushChannel     = "chat"
	pushBodyLength  = 150
	pushTimeout     = 10 * time.Second
	pushQueueSize   = 256
)

// Notifier рассылает уведомление устройствам пользователей. Узкий интерфейс
// потребителя: реализуется сервисом модуля уведомлений.
type Notifier interface {
	NotifyUsers(ctx context.Context, userIDs []string, msg notificationservice.Message) error
}

// pushJob - сообщение, о котором надо уведомить участников чата.
type pushJob struct {
	chat    domain.Chat
	message *domain.Message
}

// enqueuePush ставит уведомление в очередь, не задерживая ответ отправителю.
// Очередь полна - уведомление теряется с предупреждением: ждать FCM в запросе
// хуже, а сообщение и так придёт в поток и в историю.
func (s *Service) enqueuePush(chat *domain.Chat, msg *domain.Message) {
	if s.notifier == nil {
		return
	}

	select {
	case s.pushes <- pushJob{chat: *chat, message: msg}:
	default:
		log.Warn().Str("chat_id", chat.ID.String()).Int64("seq", msg.Seq).Msg("push queue is full, push dropped")
	}
}

// RunPushDispatcher рассылает уведомления о новых сообщениях, пока не отменят
// контекст, а потом дорассылает очередь. Начатая рассылка отменой не рвётся,
// её держит pushTimeout. Воркеров может быть несколько на одной очереди. Без
// рассылки (нет ключа Firebase) сразу выходит.
func (s *Service) RunPushDispatcher(ctx context.Context) {
	if s.notifier == nil {
		return
	}

	jobCtx := context.WithoutCancel(ctx)
	log.Debug().Msg("chat push dispatcher started")
	for {
		select {
		case <-ctx.Done():
			s.drainPushes(jobCtx)
			return
		case job := <-s.pushes:
			s.notify(jobCtx, job)
		}
	}
}

// drainPushes рассылает то, что успели поставить в очередь до остановки:
// процесс ещё ждёт воркеров SHUTDOWN_TIMEOUT.
func (s *Service) drainPushes(ctx context.Context) {
	for sent := 0; ; sent++ {
		select {
		case job := <-s.pushes:
			s.notify(ctx, job)
		default:
			log.Debug().Int("drained", sent).Msg("chat push dispatcher stopped")
			return
		}
	}
}

// notify уведомляет участников чата о сообщении, кроме отправителя.
func (s *Service) notify(ctx context.Context, job pushJob) {
	op := logger.NewLogOp(ctx, log, "notify")

	ctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()

	members, err := s.chats.MemberIDs(ctx, job.chat.ID)
	if err != nil {
		op.Failed(err).Str("chat_id", job.chat.ID.String()).Msg("failed to list push recipients")
		return
	}

	recipients := make([]string, 0, len(members))
	for _, id := range members {
		if id != job.message.SenderID {
			recipients = append(recipients, id)
		}
	}
	if len(recipients) == 0 {
		return
	}

	err = s.notifier.NotifyUsers(ctx, recipients, notificationservice.Message{
		Title: chatTitle(&job.chat, s.now()),
		Body:  pushBody(job.message),
		Data: map[string]string{
			"type":    pushChatMessage,
			"chat_id": job.chat.ID.String(),
			"seq":     strconv.FormatInt(job.message.Seq, 10),
		},
		Thread:  job.chat.ID.String(),
		Channel: pushChannel,
	})
	if err != nil {
		op.Failed(err).Str("chat_id", job.chat.ID.String()).Int64("seq", job.message.Seq).Msg("failed to send chat push")
	}
}

// attachmentLabels - чем назвать сообщение без текста в уведомлении.
var attachmentLabels = map[string]string{
	domain.AttachmentImage: "Фото",
	domain.AttachmentVideo: "Видео",
	domain.AttachmentFile:  "Файл",
}

// pushBody - текст уведомления: «Имя: начало сообщения» или «Имя: Фото».
func pushBody(msg *domain.Message) string {
	text := strings.Join(strings.Fields(msg.Content), " ")
	if text == "" && len(msg.Attachments) > 0 {
		text = attachmentLabels[msg.Attachments[0].Kind]
	}
	if utf8.RuneCountInString(text) > pushBodyLength {
		text = string([]rune(text)[:pushBodyLength]) + "…"
	}

	return msg.SenderName + ": " + text
}
