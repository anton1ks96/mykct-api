package handler

import (
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/google/uuid"
)

// TestMessageOrTombstone - удалённое сообщение уходит надгробием, живое - целиком.
func TestMessageOrTombstone(t *testing.T) {
	msg := &domain.Message{ChatID: uuid.New(), Seq: 3, DeletedAt: time.Now()}
	if got, ok := newMessageOrTombstone(msg).(tombstoneResponse); !ok || !got.Deleted || got.Seq != 3 {
		t.Fatalf("deleted message = %+v, want tombstone of seq 3", newMessageOrTombstone(msg))
	}

	msg.DeletedAt = time.Time{}
	if _, ok := newMessageOrTombstone(msg).(messageResponse); !ok {
		t.Fatalf("live message = %+v, want messageResponse", newMessageOrTombstone(msg))
	}
}
