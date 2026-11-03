package s3

import (
	"context"
	"testing"
	"time"

	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/anton1ks96/mykct-api/pkg/logger"
)

// TestPrepareBucketStopsWithContext - недоступное хранилище не держит воркер
// после отмены контекста: остановка сервиса его дождётся.
func TestPrepareBucketStopsWithContext(t *testing.T) {
	logger.Init("s3test", "error", false)

	clients, err := NewClients(config.S3Config{
		Endpoint:  "127.0.0.1:1",
		PublicURL: "http://127.0.0.1:1",
		AccessKey: "mykct",
		SecretKey: "mykct-secret",
		Bucket:    "mykct-chat",
		Region:    "us-east-1",
	})
	if err != nil {
		t.Fatalf("NewClients() returned error: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() {
		clients.PrepareBucket(ctx, "us-east-1", "upload/")
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("PrepareBucket() kept running after its context was cancelled")
	}
}
