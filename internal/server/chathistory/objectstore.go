// 职责: MinIO（S3 兼容）对象存储客户端，带单次上传超时和连续失败熔断。
// 关联文件:
//
//	internal/server/chathistory/config.go
//	internal/server/chathistory/attachments.go
//
// 注意事项:
//
//	使用 path-style 寻址，MinIO 不支持 virtual-hosted 风格。
//	熔断打开期间 Put 直接返回 ErrObjectStoreUnavailable，不访问底层，避免故障时长时间占着数据库事务。
package chathistory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// ErrObjectStoreUnavailable 表示熔断打开，上传被直接拒绝。
var ErrObjectStoreUnavailable = errors.New("object store unavailable")

// ObjectStore 是附件上传所需的最小对象存储接口。
type ObjectStore interface {
	Put(ctx context.Context, key string, body []byte, contentType string) error
}

type s3ObjectStore struct {
	client  *s3.Client
	bucket  string
	timeout time.Duration
}

// NewS3ObjectStore 创建基于 aws-sdk-go-v2 的对象存储客户端。
// uploadTimeout 为单次 Put 的超时，<=0 表示不额外限制。
func NewS3ObjectStore(cfg ObjectStoreConfig, uploadTimeout time.Duration) (ObjectStore, error) {
	if cfg.Endpoint == "" || cfg.Bucket == "" {
		return nil, errors.New("chathistory: object store endpoint and bucket are required")
	}

	endpoint := cfg.Endpoint
	if !strings.Contains(endpoint, "://") {
		scheme := "http"
		if cfg.UseTLS {
			scheme = "https"
		}

		endpoint = scheme + "://" + endpoint
	}

	client := s3.New(s3.Options{
		Region:       cfg.Region,
		Credentials:  credentials.NewStaticCredentialsProvider(cfg.AccessKey, cfg.SecretKey, ""),
		BaseEndpoint: aws.String(endpoint),
		UsePathStyle: true,
		// 兼容 MinIO：仅在操作要求时计算校验和。
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		// 重试会延长占用事务的时间，交给熔断和上层处理。
		RetryMaxAttempts: 1,
	})

	return &s3ObjectStore{client: client, bucket: cfg.Bucket, timeout: uploadTimeout}, nil
}

func (s *s3ObjectStore) Put(ctx context.Context, key string, body []byte, contentType string) error {
	if s.timeout > 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, s.timeout)
		defer cancel()
	}

	in := &s3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(key),
		Body:          bytes.NewReader(body),
		ContentLength: aws.Int64(int64(len(body))),
	}
	if contentType != "" {
		in.ContentType = aws.String(contentType)
	}

	if _, err := s.client.PutObject(ctx, in); err != nil {
		return fmt.Errorf("chathistory: put object: %w", err)
	}

	return nil
}

type breakerStore struct {
	inner    ObjectStore
	failures int
	open     time.Duration
	now      func() time.Time

	mu        sync.Mutex
	consec    int
	openUntil time.Time
}

// withBreaker 包装 s：连续 failures 次失败后熔断 open 时长；熔断期间不访问底层。
// open 时长过后放行一次试探调用（半开），成功则恢复，失败则重新熔断。
func withBreaker(s ObjectStore, failures int, open time.Duration, now func() time.Time) ObjectStore {
	if now == nil {
		now = time.Now
	}

	return &breakerStore{inner: s, failures: failures, open: open, now: now}
}

func (b *breakerStore) Put(ctx context.Context, key string, body []byte, contentType string) error {
	b.mu.Lock()

	if !b.openUntil.IsZero() {
		if b.now().Before(b.openUntil) {
			b.mu.Unlock()
			return ErrObjectStoreUnavailable
		}
		// 半开：只放行当前这一次，其余调用在试探结果出来前继续被拒绝。
		b.openUntil = b.now().Add(b.open)
	}

	b.mu.Unlock()

	err := b.inner.Put(ctx, key, body, contentType)

	b.mu.Lock()
	defer b.mu.Unlock()

	if err == nil {
		b.consec = 0
		b.openUntil = time.Time{}

		return nil
	}

	if ctx.Err() != nil {
		// 调用方自己取消或超时，不代表对象存储故障；半开试探被取消时重新允许下一次试探。
		if !b.openUntil.IsZero() {
			b.openUntil = b.now()
		}

		return err
	}

	b.consec++
	if b.consec >= b.failures {
		b.openUntil = b.now().Add(b.open)
	}

	return err
}
