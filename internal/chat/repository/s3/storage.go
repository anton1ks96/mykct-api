// Package s3 реализует хранилище файлов вложений поверх S3 (MinIO).
package s3

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/chat/repository"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	pkgs3 "github.com/anton1ks96/mykct-api/pkg/s3"
	"github.com/minio/minio-go/v7"
)

// Соответствие интерфейсу проверяется на этапе компиляции.
var _ repository.Storage = (*Storage)(nil)

var log = logger.ComponentLogger("chat.storage")

// Storage хранит файлы вложений в бакете S3.
type Storage struct {
	clients *pkgs3.Clients
}

// NewStorage создаёт хранилище поверх клиентов S3.
func NewStorage(clients *pkgs3.Clients) *Storage {
	return &Storage{clients: clients}
}

// PresignUpload выдаёт форму presigned POST. Ключ, тип и размер ставит только
// сервер: политика minio-go собирает JSON без экранирования, а клиент не
// должен загрузить ни другой файл, ни другого размера.
func (s *Storage) PresignUpload(ctx context.Context, key, mime string, size int64, expiresAt time.Time) (*domain.UploadForm, error) {
	policy := minio.NewPostPolicy()
	if err := errors.Join(
		policy.SetBucket(s.clients.Bucket),
		policy.SetKey(key),
		policy.SetExpires(expiresAt),
		policy.SetContentType(mime),
		policy.SetContentLengthRange(size, size),
	); err != nil {
		return nil, fmt.Errorf("failed to build upload policy: %w", err)
	}

	target, fields, err := s.clients.Public.PresignedPostPolicy(ctx, policy)
	if err != nil {
		logger.NewLogOp(ctx, log, "PresignUpload").Failed(err).Msg("failed to presign upload")
		return nil, fmt.Errorf("failed to presign upload: %w", err)
	}

	return &domain.UploadForm{URL: target.String(), Fields: fields, ExpiresAt: expiresAt}, nil
}

// Size возвращает размер загруженного объекта.
func (s *Storage) Size(ctx context.Context, key string) (int64, error) {
	info, err := s.clients.Internal.StatObject(ctx, s.clients.Bucket, key, minio.StatObjectOptions{})
	if err != nil {
		if minio.ToErrorResponse(err).Code == minio.NoSuchKey {
			return 0, domain.ErrAttachmentNotUploaded
		}
		logger.NewLogOp(ctx, log, "Size").Failed(err).Str("key", key).Msg("failed to stat object")
		return 0, fmt.Errorf("failed to stat object: %w", err)
	}

	return info.Size, nil
}

// Promote копирует объект в постоянный ключ и удаляет загрузочный. Сбой
// удаления не ошибка: файл уже на месте, а загрузочный ключ просто занимает
// место.
func (s *Storage) Promote(ctx context.Context, from, to string) error {
	op := logger.NewLogOp(ctx, log, "Promote")

	_, err := s.clients.Internal.CopyObject(ctx,
		minio.CopyDestOptions{Bucket: s.clients.Bucket, Object: to},
		minio.CopySrcOptions{Bucket: s.clients.Bucket, Object: from})
	if err != nil {
		if minio.ToErrorResponse(err).Code == minio.NoSuchKey {
			return domain.ErrAttachmentNotUploaded
		}
		op.Failed(err).Str("key", from).Msg("failed to copy object")
		return fmt.Errorf("failed to copy object: %w", err)
	}

	if err := s.clients.Internal.RemoveObject(ctx, s.clients.Bucket, from, minio.RemoveObjectOptions{}); err != nil {
		op.Warn().Err(err).Str("key", from).Msg("failed to remove upload object")
	}

	return nil
}

// PresignDownload выдаёт ссылку на скачивание. Тип и Content-Disposition
// задаются в ссылке и входят в подпись: хранилище отдаёт файл ровно так.
func (s *Storage) PresignDownload(ctx context.Context, key, mime, disposition string, ttl time.Duration) (string, error) {
	params := url.Values{}
	params.Set("response-content-type", mime)
	params.Set("response-content-disposition", disposition)

	target, err := s.clients.Public.PresignedGetObject(ctx, s.clients.Bucket, key, ttl, params)
	if err != nil {
		logger.NewLogOp(ctx, log, "PresignDownload").Failed(err).Str("key", key).Msg("failed to presign download")
		return "", fmt.Errorf("failed to presign download: %w", err)
	}

	return target.String(), nil
}

// Remove удаляет объекты; отсутствующие ошибкой не считаются.
func (s *Storage) Remove(ctx context.Context, keys []string) error {
	if len(keys) == 0 {
		return nil
	}

	objects := make(chan minio.ObjectInfo, len(keys))
	for _, key := range keys {
		objects <- minio.ObjectInfo{Key: key}
	}
	close(objects)

	var errs []error
	for result := range s.clients.Internal.RemoveObjects(ctx, s.clients.Bucket, objects, minio.RemoveObjectsOptions{}) {
		errs = append(errs, fmt.Errorf("%s: %w", result.ObjectName, result.Err))
	}
	if len(errs) > 0 {
		return fmt.Errorf("failed to remove objects: %w", errors.Join(errs...))
	}

	return nil
}
