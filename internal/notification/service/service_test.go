package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/pkg/collegetime"
)

func TestApnsConfigSoundOutsideQuietHours(t *testing.T) {
	cases := []struct {
		name  string
		hour  int
		sound bool
	}{
		{name: "утро", hour: 9, sound: true},
		{name: "день", hour: 15, sound: true},
		{name: "вечер", hour: 21, sound: true},
		{name: "начало тихих часов", hour: 22, sound: false},
		{name: "ночь", hour: 3, sound: false},
		{name: "конец тихих часов", hour: 7, sound: false},
		{name: "утро после тихих часов", hour: 8, sound: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 9, 21, tc.hour, 30, 0, 0, collegetime.TZ())

			cfg := apnsConfig(now, "")
			if !tc.sound {
				if cfg != nil {
					t.Fatalf("expected no apns config at %d:30, got %+v", tc.hour, cfg)
				}
				return
			}

			if cfg == nil || cfg.Payload == nil || cfg.Payload.Aps == nil {
				t.Fatalf("expected apns config at %d:30, got %+v", tc.hour, cfg)
			}
			if cfg.Payload.Aps.Sound != "default" {
				t.Fatalf("expected default sound at %d:30, got %q", tc.hour, cfg.Payload.Aps.Sound)
			}
		})
	}
}

// TestApnsConfigKeepsThreadAtNight - уведомление чата группируется и ночью:
// в тихие часы пропадает только звук.
func TestApnsConfigKeepsThreadAtNight(t *testing.T) {
	night := time.Date(2026, 9, 21, 23, 0, 0, 0, collegetime.TZ())
	cfg := apnsConfig(night, "chat-1")
	if cfg == nil || cfg.Payload.Aps.ThreadID != "chat-1" || cfg.Payload.Aps.Sound != "" {
		t.Fatalf("night chat config = %+v, want thread without sound", cfg)
	}

	day := time.Date(2026, 9, 21, 12, 0, 0, 0, collegetime.TZ())
	cfg = apnsConfig(day, "chat-1")
	if cfg == nil || cfg.Payload.Aps.ThreadID != "chat-1" || cfg.Payload.Aps.Sound != "default" {
		t.Fatalf("day chat config = %+v, want thread with sound", cfg)
	}
}

// TestAndroidConfigChannelAndTag - канал по умолчанию - расписание, тег - группа.
func TestAndroidConfigChannelAndTag(t *testing.T) {
	if cfg := androidConfig(Message{}); cfg.Notification.ChannelID != AndroidChannelID || cfg.Notification.Tag != "" {
		t.Errorf("default android config = %+v", cfg.Notification)
	}
	if cfg := androidConfig(Message{Channel: "chat", Thread: "chat-1"}); cfg.Notification.ChannelID != "chat" ||
		cfg.Notification.Tag != "chat-1" {
		t.Errorf("chat android config = %+v", cfg.Notification)
	}
}

// TestNotifyUsersWithoutFCM - без ключа Firebase рассылки нет, как у группы.
func TestNotifyUsersWithoutFCM(t *testing.T) {
	svc := NewService(nil, nil)
	if err := svc.NotifyUsers(context.Background(), []string{"i25s0001"}, Message{}); !errors.Is(err, ErrPushDisabled) {
		t.Fatalf("NotifyUsers() error = %v, want ErrPushDisabled", err)
	}
}
