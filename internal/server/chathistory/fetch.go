// 职责: 下载客户端提供的附件 URL，限制协议、重定向、超时和大小，并在连接时拦截内网地址（防 SSRF）。
// 关联文件:
//
//	internal/server/chathistory/attachments.go
//	internal/server/chathistory/config.go
//
// 注意事项:
//
//	地址校验放在 net.Dialer.Control 里，检查的是实际要连接的 IP，重定向和 DNS 重绑定都绕不过去；
//	不要改成只在发请求前解析一次主机名。
//	Transport.Proxy 必须为 nil，走环境变量代理时连接的是代理地址，校验会失效。
//	返回的错误不带响应体和 URL（URL 可能带签名参数），可以直接写进 error 列。
package chathistory

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"
)

var (
	// ErrTooLarge 表示响应体超过 maxBytes。
	ErrTooLarge = errors.New("attachment too large")
	// ErrBlockedAddress 表示目标解析到了不允许访问的地址。
	ErrBlockedAddress = errors.New("blocked address")
	// ErrBadScheme 表示 URL（含重定向目标）不是 http/https、缺少主机或带了 userinfo。
	ErrBadScheme = errors.New("unsupported url scheme")
)

const fetchMaxRedirects = 3

var (
	cgnatPrefix     = netip.MustParsePrefix("100.64.0.0/10")
	thisNetPrefix   = netip.MustParsePrefix("0.0.0.0/8")
	broadcastV4Addr = netip.MustParseAddr("255.255.255.255")

	// 其余不该出现在公网附件地址里的 IPv4 特殊段。
	reservedV4Prefixes = []netip.Prefix{
		netip.MustParsePrefix("240.0.0.0/4"),   // 保留（含广播地址）
		netip.MustParsePrefix("192.0.0.0/24"),  // IETF 协议分配
		netip.MustParsePrefix("198.18.0.0/15"), // 基准测试
	}

	// 内嵌 IPv4 的 IPv6 前缀，可能被转成内网 IPv4 访问，整段拒绝。
	embeddedV4Prefixes = []netip.Prefix{
		netip.MustParsePrefix("64:ff9b::/96"),    // NAT64 well-known
		netip.MustParsePrefix("64:ff9b:1::/48"),  // NAT64 local-use
		netip.MustParsePrefix("2002::/16"),       // 6to4
		netip.MustParsePrefix("::/96"),           // 已废弃的 IPv4-compatible
		netip.MustParsePrefix("::ffff:0:0:0/96"), // IPv4-translated（SIIT）
		netip.MustParsePrefix("2001::/32"),       // Teredo
		netip.MustParsePrefix("fec0::/10"),       // 已废弃的 site-local
	}
)

// defaultAllowAddr 是默认地址规则：拒绝回环、私有、链路本地、CGNAT、未指定、组播、广播和保留地址，
// IPv4-mapped IPv6 地址按其 IPv4 形式判断。
func defaultAllowAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	// 带 zone 的地址 Prefix.Contains 一律返回 false，会绕过下面的前缀判断；附件地址不需要 zone，直接拒绝。
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}

	switch {
	case addr.IsLoopback(),
		addr.IsPrivate(),
		addr.IsLinkLocalUnicast(),
		addr.IsLinkLocalMulticast(),
		addr.IsInterfaceLocalMulticast(),
		addr.IsMulticast(),
		addr.IsUnspecified(),
		cgnatPrefix.Contains(addr),
		thisNetPrefix.Contains(addr),
		addr == broadcastV4Addr:
		return false
	}

	for _, p := range reservedV4Prefixes {
		if p.Contains(addr) {
			return false
		}
	}

	for _, p := range embeddedV4Prefixes {
		if p.Contains(addr) {
			return false
		}
	}

	return true
}

// Fetcher 下载附件 URL。并发安全。
type Fetcher struct {
	client   *http.Client
	timeout  time.Duration
	maxBytes int64
}

// NewFetcher 创建默认规则的下载器。allowPrivate 只给测试用，为 true 时不做地址校验。
func NewFetcher(timeout time.Duration, maxBytes int64, allowPrivate bool) *Fetcher {
	allow := defaultAllowAddr
	if allowPrivate {
		allow = func(netip.Addr) bool { return true }
	}

	return newFetcherWithAllow(timeout, maxBytes, allow)
}

// newFetcherWithAllow 用 allow 判断实际连接的 IP 是否放行。
func newFetcherWithAllow(timeout time.Duration, maxBytes int64, allow func(netip.Addr) bool) *Fetcher {
	dialer := &net.Dialer{
		Timeout: timeout,
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return fmt.Errorf("%w: unparsable address", ErrBlockedAddress)
			}

			if !allow(ap.Addr().Unmap()) {
				return fmt.Errorf("%w: %s", ErrBlockedAddress, ap.Addr().Unmap())
			}

			return nil
		},
	}

	transport := &http.Transport{
		Proxy:                  nil,
		DialContext:            dialer.DialContext,
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    timeout,
		ResponseHeaderTimeout:  timeout,
		MaxResponseHeaderBytes: 64 << 10,
		MaxIdleConns:           16,
		IdleConnTimeout:        30 * time.Second,
	}

	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > fetchMaxRedirects {
				return fmt.Errorf("stopped after %d redirects", fetchMaxRedirects)
			}

			return checkScheme(req.URL)
		},
	}

	return &Fetcher{client: client, timeout: timeout, maxBytes: maxBytes}
}

func checkScheme(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return ErrBadScheme
	}

	if u.Host == "" {
		return fmt.Errorf("%w: missing host", ErrBadScheme)
	}

	if u.User != nil {
		return fmt.Errorf("%w: userinfo not allowed", ErrBadScheme)
	}

	return nil
}

// Fetch 下载 rawURL。超时覆盖连接、响应头和读取响应体全过程；非 2xx 返回错误。
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (body []byte, contentType string, err error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", fmt.Errorf("%w: invalid url", ErrBadScheme)
	}

	if err := checkScheme(u); err != nil {
		return nil, "", err
	}

	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", fmt.Errorf("fetch: build request: %w", stripURL(err))
	}

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("fetch: %w", stripURL(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, "", fmt.Errorf("fetch: unexpected status %d", resp.StatusCode)
	}

	if resp.ContentLength > f.maxBytes {
		return nil, "", ErrTooLarge
	}

	body, err = io.ReadAll(io.LimitReader(resp.Body, f.maxBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("fetch: read body: %w", stripURL(err))
	}

	if int64(len(body)) > f.maxBytes {
		return nil, "", ErrTooLarge
	}

	return body, resp.Header.Get("Content-Type"), nil
}

// stripURL 去掉 *url.Error 里的 URL，避免签名参数等敏感信息进入错误列和日志。
func stripURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}

	return err
}
