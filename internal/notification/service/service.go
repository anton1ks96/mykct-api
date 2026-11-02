// Package service реализует юзкейсы push-уведомлений: учёт устройств и
// рассылку через Firebase Cloud Messaging.
package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"firebase.google.com/go/v4/messaging"
	"github.com/anton1ks96/mykct-api/internal/notification/domain"
	"github.com/anton1ks96/mykct-api/pkg/collegetime"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

var log = logger.ComponentLogger("notification.service")

// maxTokensPerBatch - предел FCM на один multicast-запрос.
const maxTokensPerBatch = 500

// AndroidChannelID - канал уведомлений расписания на Android. Клиент заводит
// канал с тем же идентификатором, иначе система положит пуш в канал по умолчанию.
const AndroidChannelID = "schedule"

// Message - уведомление для рассылки.
type Message struct {
	Title   string
	Body    string
	Data    map[string]string // Что открыть по нажатию: type и его параметры
	Thread  string            // Группа уведомлений: iOS thread-id, Android tag; пусто - без группы
	Channel string            // Канал Android; пусто - канал расписания
}

// ErrPushDisabled - рассылка выключена: не задан ключ сервисного аккаунта.
var ErrPushDisabled = errors.New("push notifications are disabled")

// Devices - хранилище устройств. Реализуется postgres.DeviceRepository.
type Devices interface {
	Upsert(ctx context.Context, device *domain.Device) error
	DeleteTokens(ctx context.Context, tokens []string) error
	TokensByGroup(ctx context.Context, group string) ([]string, error)
	TokensByUsers(ctx context.Context, userIDs []string) ([]string, error)
}

// Service учитывает устройства и рассылает на них уведомления.
type Service struct {
	devices Devices
	fcm     *messaging.Client // nil - рассылка выключена, устройства всё равно копятся
}

// NewService собирает сервис. fcm может быть nil: тогда регистрация работает, а
// NotifyGroup отвечает ErrPushDisabled.
func NewService(devices Devices, fcm *messaging.Client) *Service {
	return &Service{devices: devices, fcm: fcm}
}

// RegisterDeviceInput - устройство, которое прислал клиент, и его владелец из токена.
type RegisterDeviceInput struct {
	DeviceID      string
	Token         string
	Platform      string
	UserID        string
	AcademicGroup string
}

// RegisterDevice запоминает устройство за пользователем и его группой.
func (s *Service) RegisterDevice(ctx context.Context, input RegisterDeviceInput) error {
	return s.devices.Upsert(ctx, &domain.Device{
		DeviceID:      input.DeviceID,
		Token:         input.Token,
		Platform:      input.Platform,
		UserID:        input.UserID,
		AcademicGroup: input.AcademicGroup,
		UpdatedAt:     time.Now().UTC(),
	})
}

// UnregisterDevice забывает устройство по токену - при выходе из аккаунта.
func (s *Service) UnregisterDevice(ctx context.Context, token string) error {
	return s.devices.DeleteTokens(ctx, []string{token})
}

// quietFrom и quietTo - окно по времени колледжа, когда пуш приходит без
// звука: воркер расписания крутится круглосуточно, а будить группу ночью нельзя
const (
	quietFrom = 22
	quietTo   = 8
)

// apnsConfig задаёт звук и группу уведомления. Общий notification FCM кладёт в
// aps.alert, а звук и thread-id живут только в самом aps, поэтому без этого
// блока баннер приходит молча и вне группы. В тихие часы пропадает только звук:
// группа чата нужна и ночью. Нет ни звука, ни группы - блока нет вовсе.
func apnsConfig(now time.Time, thread string) *messaging.APNSConfig {
	hour := now.In(collegetime.TZ()).Hour()
	quiet := hour >= quietFrom || hour < quietTo
	if quiet && thread == "" {
		return nil
	}

	aps := &messaging.Aps{ThreadID: thread}
	if !quiet {
		aps.Sound = "default"
	}

	return &messaging.APNSConfig{Payload: &messaging.APNSPayload{Aps: aps}}
}

// androidConfig задаёт канал и тег: уведомление с тем же тегом заменяет
// предыдущее, и чат не засыпает шторку десятком строк.
func androidConfig(msg Message) *messaging.AndroidConfig {
	channel := msg.Channel
	if channel == "" {
		channel = AndroidChannelID
	}

	return &messaging.AndroidConfig{
		Notification: &messaging.AndroidNotification{ChannelID: channel, Tag: msg.Thread},
	}
}

// NotifyGroup рассылает уведомление всем устройствам группы. Токены, которые
// FCM назвал мёртвыми, удаляются по ходу.
func (s *Service) NotifyGroup(ctx context.Context, group, title, body string, data map[string]string) error {
	if s.fcm == nil {
		return ErrPushDisabled
	}

	op := logger.NewLogOp(ctx, log, "NotifyGroup")

	tokens, err := s.devices.TokensByGroup(ctx, group)
	if err != nil {
		return err
	}
	if len(tokens) == 0 {
		op.Debug().Str("group", group).Msg("no devices in group")
		return nil
	}

	if err := s.send(ctx, op, tokens, Message{Title: title, Body: body, Data: data}); err != nil {
		return fmt.Errorf("failed to send push to group %s: %w", group, err)
	}

	return nil
}

// NotifyUsers рассылает уведомление всем устройствам пользователей - например,
// участникам чата без отправителя. Токены, которые FCM назвал мёртвыми,
// удаляются по ходу.
func (s *Service) NotifyUsers(ctx context.Context, userIDs []string, msg Message) error {
	if s.fcm == nil {
		return ErrPushDisabled
	}

	op := logger.NewLogOp(ctx, log, "NotifyUsers")

	if len(userIDs) == 0 {
		return nil
	}

	tokens, err := s.devices.TokensByUsers(ctx, userIDs)
	if err != nil {
		return err
	}
	if len(tokens) == 0 {
		op.Debug().Int("users", len(userIDs)).Msg("no devices for users")
		return nil
	}

	if err := s.send(ctx, op, tokens, msg); err != nil {
		return fmt.Errorf("failed to send push to %d users: %w", len(userIDs), err)
	}

	return nil
}

// send рассылает уведомление пачками по пределу FCM и удаляет мёртвые токены.
func (s *Service) send(ctx context.Context, op *logger.LogOp, tokens []string, msg Message) error {
	var sent, failed int
	var dead []string
	for start := 0; start < len(tokens); start += maxTokensPerBatch {
		batch := tokens[start:min(start+maxTokensPerBatch, len(tokens))]

		resp, err := s.fcm.SendEachForMulticast(ctx, &messaging.MulticastMessage{
			Tokens:       batch,
			Notification: &messaging.Notification{Title: msg.Title, Body: msg.Body},
			Data:         msg.Data,
			Android:      androidConfig(msg),
			APNS:         apnsConfig(time.Now(), msg.Thread),
		})
		if err != nil {
			return err
		}

		sent += resp.SuccessCount
		for i, r := range resp.Responses {
			if r.Success {
				continue
			}
			// InvalidArgument сюда не входит: его же FCM отвечает на кривой
			// payload, и тогда удаление снесло бы все токены разом
			if messaging.IsUnregistered(r.Error) || messaging.IsSenderIDMismatch(r.Error) {
				dead = append(dead, batch[i])
				continue
			}
			failed++
			op.Warn().Err(r.Error).Str("type", msg.Data["type"]).Msg("push was not delivered")
		}
	}

	if err := s.devices.DeleteTokens(ctx, dead); err != nil {
		op.Warn().Err(err).Msg("failed to drop dead tokens")
	}

	op.Info().Str("type", msg.Data["type"]).Int("sent", sent).Int("failed", failed).
		Int("dead", len(dead)).Msg("push sent")

	return nil
}
