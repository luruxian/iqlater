// 职责: 验证对象存储熔断、S3 上传超时和路径风格请求。
// 关联文件:
//
//	internal/server/chathistory/objectstore.go
package chathistory

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type fakeStore struct {
	calls int
	err   error
}

func (f *fakeStore) Put(context.Context, string, []byte, string) error {
	f.calls++
	return f.err
}

func TestBreakerOpensAfterFiveFailures(t *testing.T) {
	inner := &fakeStore{err: errors.New("boom")}
	now := time.Unix(1000, 0)
	s := withBreaker(inner, 5, 30*time.Second, func() time.Time { return now })

	for range 5 {
		err := s.Put(t.Context(), "k", nil, "")
		require.EqualError(t, err, "boom")
	}
	require.Equal(t, 5, inner.calls)

	err := s.Put(t.Context(), "k", nil, "")
	require.ErrorIs(t, err, ErrObjectStoreUnavailable)
	require.Equal(t, 5, inner.calls)

	now = now.Add(31 * time.Second)
	inner.err = nil
	require.NoError(t, s.Put(t.Context(), "k", nil, ""))
	require.Equal(t, 6, inner.calls)

	// 成功后恢复；失败计数已重置。
	inner.err = errors.New("boom")
	require.Error(t, s.Put(t.Context(), "k", nil, ""))
	require.NotErrorIs(t, s.Put(t.Context(), "k", nil, ""), ErrObjectStoreUnavailable)
}

func TestBreakerHalfOpenFailureReopens(t *testing.T) {
	inner := &fakeStore{err: errors.New("boom")}
	now := time.Unix(1000, 0)
	s := withBreaker(inner, 2, 30*time.Second, func() time.Time { return now })
	_ = s.Put(t.Context(), "k", nil, "")
	_ = s.Put(t.Context(), "k", nil, "")
	now = now.Add(31 * time.Second)
	require.EqualError(t, s.Put(t.Context(), "k", nil, ""), "boom")
	require.ErrorIs(t, s.Put(t.Context(), "k", nil, ""), ErrObjectStoreUnavailable)
}

func TestBreakerSuccessResetsCount(t *testing.T) {
	inner := &fakeStore{err: errors.New("boom")}
	s := withBreaker(inner, 3, time.Minute, time.Now)
	_ = s.Put(t.Context(), "k", nil, "")
	_ = s.Put(t.Context(), "k", nil, "")
	inner.err = nil
	require.NoError(t, s.Put(t.Context(), "k", nil, ""))
	inner.err = errors.New("boom")
	_ = s.Put(t.Context(), "k", nil, "")
	_ = s.Put(t.Context(), "k", nil, "")
	require.NotErrorIs(t, s.Put(t.Context(), "k", nil, ""), ErrObjectStoreUnavailable)
}

func TestS3UploadTimeout(t *testing.T) {
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-done:
		}
	}))
	defer srv.Close()
	defer close(done)

	store, err := NewS3ObjectStore(ObjectStoreConfig{
		Endpoint: strings.TrimPrefix(srv.URL, "http://"), Bucket: "b", AccessKey: "a", SecretKey: "s", Region: "us-east-1",
	}, 100*time.Millisecond)
	require.NoError(t, err)

	start := time.Now()
	err = store.Put(t.Context(), "k", []byte("x"), "image/png")
	require.Error(t, err)
	require.Less(t, time.Since(start), time.Second)
}

func TestS3PutPathStyleRequest(t *testing.T) {
	var method, path, ctype string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, ctype = r.Method, r.URL.Path, r.Header.Get("Content-Type")
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	store, err := NewS3ObjectStore(ObjectStoreConfig{
		Endpoint: strings.TrimPrefix(srv.URL, "http://"), Bucket: "bkt", AccessKey: "a", SecretKey: "s", Region: "us-east-1",
	}, 5*time.Second)
	require.NoError(t, err)

	require.NoError(t, store.Put(t.Context(), "attachments/1/x.png", []byte("hi"), "image/png"))
	require.Equal(t, http.MethodPut, method)
	require.Equal(t, "/bkt/attachments/1/x.png", path)
	require.Equal(t, "image/png", ctype)
	require.NotEmpty(t, body)
}

func TestBreakerIgnoresCallerContextErrors(t *testing.T) {
	inner := &fakeStore{err: context.Canceled}
	s := withBreaker(inner, 2, time.Minute, time.Now)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 5 {
		require.Error(t, s.Put(ctx, "k", nil, ""))
	}
	require.Equal(t, 5, inner.calls)
	require.NotErrorIs(t, s.Put(ctx, "k", nil, ""), ErrObjectStoreUnavailable)
}
