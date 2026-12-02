// 职责: 验证附件 URL 下载的防 SSRF 地址校验、协议限制、重定向和大小限制。
// 关联文件:
//
//	internal/server/chathistory/fetch.go
package chathistory

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFetchBlocksLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("secret"))
	}))
	defer srv.Close()

	f := NewFetcher(5*time.Second, 1024, false)
	body, _, err := f.Fetch(context.Background(), srv.URL)
	require.ErrorIs(t, err, ErrBlockedAddress)
	require.Nil(t, body)
	require.NotContains(t, err.Error(), "secret")

	// allowPrivate 只给测试放行，放行后同一地址可以下载。
	f = NewFetcher(5*time.Second, 1024, true)
	body, ct, err := f.Fetch(context.Background(), srv.URL)
	require.NoError(t, err)
	require.Equal(t, "secret", string(body))
	require.Contains(t, ct, "text/plain")
}

func onlyLoopbackV4(addr netip.Addr) bool {
	return addr == netip.MustParseAddr("127.0.0.1")
}

func TestFetchBlocksRedirectToMetadata(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer srv.Close()

	f := newFetcherWithAllow(5*time.Second, 1024, onlyLoopbackV4)
	_, _, err := f.Fetch(context.Background(), srv.URL)
	require.ErrorIs(t, err, ErrBlockedAddress)
}

func TestFetchRedirectLimitAndScheme(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/file":
			http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
		case "/userinfo":
			http.Redirect(w, r, "http://user:pass@127.0.0.1:1/", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/three":
			// /three -> /r1 -> /r2 -> /ok：恰好 3 次重定向，允许。
			http.Redirect(w, r, "/r1", http.StatusFound)
		case "/r1":
			http.Redirect(w, r, "/r2", http.StatusFound)
		case "/r2":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/ok":
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer srv.Close()

	f := newFetcherWithAllow(5*time.Second, 1024, onlyLoopbackV4)

	_, _, err := f.Fetch(context.Background(), srv.URL+"/file")
	require.ErrorIs(t, err, ErrBadScheme)

	_, _, err = f.Fetch(context.Background(), srv.URL+"/userinfo")
	require.ErrorIs(t, err, ErrBadScheme)
	require.NotContains(t, err.Error(), "pass")

	hits.Store(0)
	_, _, err = f.Fetch(context.Background(), srv.URL+"/loop")
	require.Error(t, err)
	require.EqualValues(t, 4, hits.Load()) // 初始请求 + 3 次重定向

	body, _, err := f.Fetch(context.Background(), srv.URL+"/three")
	require.NoError(t, err)
	require.Equal(t, "ok", string(body))
}

func TestFetchBlocksPrivateRanges(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.255.255.254", "::1",
		"10.0.0.1", "172.16.0.1", "172.31.255.255", "192.168.1.1",
		"100.64.0.1", "100.127.255.255",
		"fd00::1", "fc00::1",
		"169.254.169.254", "fe80::1",
		"0.0.0.0", "::",
		"224.0.0.1", "239.255.255.250", "ff02::1", "ff05::1",
		"255.255.255.255",
		// 保留段、IETF 协议分配、基准测试段。
		"240.0.0.1", "250.1.2.3", "192.0.0.1", "192.0.0.255", "198.18.0.1", "198.19.255.255",
		"::ffff:240.0.0.1", "::ffff:198.18.0.1",
		// IPv4-mapped IPv6 形式也要拦。
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254",
		"::ffff:100.64.0.1", "::ffff:0.0.0.0", "::ffff:255.255.255.255",
		// 内嵌 IPv4 的 IPv6 前缀：NAT64、6to4、IPv4-compatible，连公网 IPv4 也一并拒绝。
		"64:ff9b::7f00:1", "64:ff9b::808:808", "64:ff9b:1::a00:1", "2002:7f00:1::1", "2002:808:808::1",
		"::127.0.0.1", "::10.0.0.1", "::8.8.8.8",
		// 带 zone 的地址一律拒绝，否则 Prefix.Contains 会漏判。
		"64:ff9b::a9fe:a9fe%1", "2002:a00:1::1%1", "::127.0.0.1%1", "2606:4700:4700::1111%1",
		// IPv4-translated（SIIT）、Teredo、已废弃的 site-local。
		"::ffff:0:a00:1", "::ffff:0:808:808", "2001::1", "2001:0:4136:e378:8000:63bf:3fff:fdd2", "fec0::1", "feff::1",
	}
	for _, s := range blocked {
		require.Falsef(t, defaultAllowAddr(netip.MustParseAddr(s)), "%s should be blocked", s)
	}

	allowed := []string{
		"8.8.8.8", "1.1.1.1", "172.32.0.1", "100.128.0.1", "192.169.0.1",
		"192.0.1.1", "198.17.255.255", "198.20.0.1",
		"2606:4700:4700::1111", "::ffff:8.8.8.8",
	}
	for _, s := range allowed {
		require.Truef(t, defaultAllowAddr(netip.MustParseAddr(s)), "%s should be allowed", s)
	}

	// 端到端：拦截发生在连接前，不会真的访问这些地址。
	f := NewFetcher(2*time.Second, 1024, false)
	for _, u := range []string{
		"http://10.0.0.1/",
		"http://172.16.0.1/",
		"http://192.168.1.1/",
		"http://100.64.0.1/",
		"http://[fd00::1]/",
		"http://[fe80::1]/",
		"http://0.0.0.0/",
		"http://[::ffff:127.0.0.1]/",
		"http://localhost/",
		"http://[64:ff9b::a9fe:a9fe]/",
		"http://[2002:a00:1::1]/",
		"http://[64:ff9b::a9fe:a9fe%251]/",
		"http://[::ffff:0:a00:1]/",
		"http://[2001::1]/",
		"http://[fec0::1]/",
	} {
		_, _, err := f.Fetch(context.Background(), u)
		require.ErrorIsf(t, err, ErrBlockedAddress, "%s: %v", u, err)
	}
}

func TestFetchRejectsScheme(t *testing.T) {
	f := NewFetcher(2*time.Second, 1024, false)
	for _, u := range []string{"file:///etc/passwd", "gopher://example.com/", "ftp://example.com/x", "//example.com/x", "not a url", "http://user:pass@example.com/", "https://user@example.com/"} {
		_, _, err := f.Fetch(context.Background(), u)
		require.ErrorIsf(t, err, ErrBadScheme, "%s", u)
	}
}

func TestFetchTooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/chunked" {
			// 不带 Content-Length，靠 LimitReader 判断。
			w.(http.Flusher).Flush()
		}
		_, _ = w.Write([]byte("01234567890"))
	}))
	defer srv.Close()

	f := newFetcherWithAllow(5*time.Second, 10, onlyLoopbackV4)
	_, _, err := f.Fetch(context.Background(), srv.URL)
	require.ErrorIs(t, err, ErrTooLarge)
	_, _, err = f.Fetch(context.Background(), srv.URL+"/chunked")
	require.ErrorIs(t, err, ErrTooLarge)

	f = newFetcherWithAllow(5*time.Second, 11, onlyLoopbackV4)
	body, _, err := f.Fetch(context.Background(), srv.URL+"/chunked")
	require.NoError(t, err)
	require.Len(t, body, 11)
}

func TestFetchNon2xxAndTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("private-body"))
	}))
	defer srv.Close()

	f := newFetcherWithAllow(200*time.Millisecond, 1024, onlyLoopbackV4)
	body, _, err := f.Fetch(context.Background(), srv.URL+"/missing")
	require.Error(t, err)
	require.Nil(t, body)
	require.Contains(t, err.Error(), "404")
	require.NotContains(t, err.Error(), "private-body")

	start := time.Now()
	_, _, err = f.Fetch(context.Background(), srv.URL+"/slow")
	require.Error(t, err)
	require.True(t, errors.Is(err, context.DeadlineExceeded), "%v", err)
	require.Less(t, time.Since(start), 3*time.Second)
}

func TestFetchRejectsLargeContentLengthEarly(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000000")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		// 声明了大 Content-Length 后不发送响应体：只有提前拒绝才能很快返回。
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)

	f := newFetcherWithAllow(5*time.Second, 10, onlyLoopbackV4)
	start := time.Now()
	_, _, err := f.Fetch(context.Background(), srv.URL)
	require.ErrorIs(t, err, ErrTooLarge)
	require.Less(t, time.Since(start), time.Second)
}
