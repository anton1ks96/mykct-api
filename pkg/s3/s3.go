// Package s3 поднимает клиентов S3-совместимого хранилища (MinIO) для вложений.
package s3

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/anton1ks96/mykct-api/internal/platform/config"
	"github.com/anton1ks96/mykct-api/pkg/logger"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/lifecycle"
)

// Clients - два клиента одного хранилища. Подпись presigned-ссылки включает
// хост, поэтому подписывать надо под адрес, который видят телефоны, а ходить -
// по внутреннему адресу сети сервиса.
type Clients struct {
	Internal *minio.Client // Операции с объектами по S3_ENDPOINT
	Public   *minio.Client // Только подпись ссылок под S3_PUBLIC_URL; в сеть не ходит
	Bucket   string
}

// NewClients создаёт клиентов из конфигурации. Регион задан явно: без него
// подпись ссылки сначала спрашивает регион бакета по сети, а публичный адрес
// изнутри сервиса может быть недоступен.
func NewClients(cfg config.S3Config) (*Clients, error) {
	internal, err := minio.New(cfg.Endpoint, options(cfg, cfg.UseSSL))
	if err != nil {
		return nil, fmt.Errorf("failed to create S3 client: %w", err)
	}

	public, err := url.Parse(cfg.PublicURL)
	if err != nil || public.Host == "" || (public.Scheme != "http" && public.Scheme != "https") {
		return nil, fmt.Errorf("S3_PUBLIC_URL must be an absolute http(s) URL, got %q", cfg.PublicURL)
	}
	if public.Path != "" && public.Path != "/" {
		return nil, fmt.Errorf("S3_PUBLIC_URL must not have a path: path-style URLs put the bucket there")
	}

	signer, err := minio.New(public.Host, options(cfg, public.Scheme == "https"))
	if err != nil {
		return nil, fmt.Errorf("failed to create S3 signing client: %w", err)
	}

	return &Clients{Internal: internal, Public: signer, Bucket: cfg.Bucket}, nil
}

// options - общие настройки клиентов: статические ключи (цепочки IAM ходят в
// сеть), явный регион и бакет в пути, а не в поддомене.
func options(cfg config.S3Config, secure bool) *minio.Options {
	return &minio.Options{
		Creds:        credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure:       secure,
		Region:       cfg.Region,
		BucketLookup: minio.BucketLookupPath,
	}
}

// EnsureBucket создаёт бакет, если его ещё нет, и ставит правило: объекты под
// префиксами temporary живут сутки. Правило заменяет весь lifecycle бакета.
// Бакет приватный: объекты отдаются только по presigned-ссылкам.
func (c *Clients) EnsureBucket(ctx context.Context, region string, temporary ...string) error {
	exists, err := c.Internal.BucketExists(ctx, c.Bucket)
	if err != nil {
		return fmt.Errorf("failed to check bucket %s: %w", c.Bucket, err)
	}
	if !exists {
		if err := c.Internal.MakeBucket(ctx, c.Bucket, minio.MakeBucketOptions{Region: region}); err != nil {
			return fmt.Errorf("failed to create bucket %s: %w", c.Bucket, err)
		}
		logger.Info().Str("bucket", c.Bucket).Msg("S3 bucket created")
	}

	if len(temporary) == 0 {
		return nil
	}
	rules := lifecycle.NewConfiguration()
	for _, prefix := range temporary {
		rules.Rules = append(rules.Rules, lifecycle.Rule{
			ID:         "expire-" + strings.Trim(prefix, "/"),
			Status:     "Enabled",
			RuleFilter: lifecycle.Filter{Prefix: prefix},
			Expiration: lifecycle.Expiration{Days: 1},
		})
	}
	if err := c.Internal.SetBucketLifecycle(ctx, c.Bucket, rules); err != nil {
		return fmt.Errorf("failed to set lifecycle of bucket %s: %w", c.Bucket, err)
	}

	return nil
}
