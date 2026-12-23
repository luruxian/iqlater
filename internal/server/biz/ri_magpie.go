// 职责: 仅为轮次诊断异步读取本地 Magpie 网关的模型规格，不更改渠道和模型配置。
// 关联文件:
//   internal/server/biz/ri_context_limit.go
//   internal/server/biz/fx_module.go
// 注意事项: 只访问既有内部渠道，不跟随重定向，不记录密钥或响应正文。

package biz

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/objects"
	"go.uber.org/fx"
)

type riMagpieCatalog struct {
	mu      sync.RWMutex
	values  riLimits
	expires time.Time
}

func (c *riMagpieCatalog) snapshot() riLimits {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if time.Now().After(c.expires) {
		return nil
	}
	return c.values
}
func riMagpieValue(v map[string]json.RawMessage, keys ...string) int {
	for _, k := range keys {
		var n int
		if json.Unmarshal(v[k], &n) == nil && n > 0 {
			return n
		}
	}
	return 0
}
func riMagpieList(body []byte, channel int) (riLimits, []string) {
	var response struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	if json.Unmarshal(body, &response) != nil || response.Data == nil {
		return nil, nil
	}
	refs := riLimits{}
	fields := []string{}
	for _, row := range response.Data {
		var id string
		if json.Unmarshal(row["id"], &id) != nil || id == "" {
			continue
		}
		if len(fields) == 0 {
			for k := range row {
				if riSafeName(k) != "" {
					fields = append(fields, k)
				}
			}
			sort.Strings(fields)
		}
		size := riMagpieValue(row, "context_window", "context_length", "max_context_length", "contextWindow", "context_length_tokens", "max_input_tokens", "input_token_limit")
		output := riMagpieValue(row, "max_output_tokens", "output_token_limit", "maxOutputTokens")
		var lim map[string]json.RawMessage
		if json.Unmarshal(row["limit"], &lim) == nil {
			if size == 0 {
				size = riMagpieValue(lim, "context", "input")
			}
			if output == 0 {
				output = riMagpieValue(lim, "output")
			}
		}
		refs.add(riLimitKey{channel, id}, objects.ModelCardLimit{Context: size, Output: output}, "magpie_catalog")
	}
	return refs, fields
}
func riMagpieURL(base string) string {
	switch strings.TrimSuffix(base, "/") {
	case "http://magpie:3425", "http://magpie:3425/v1":
		return "http://magpie:3425/v1/models"
	}
	return ""
}
func (c *riMagpieCatalog) refresh(ctx context.Context, channels []*Channel, client *http.Client) {
	refs := riLimits{}
	failed := false
	for _, ch := range channels {
		if ch == nil || ch.Channel == nil {
			continue
		}
		endpoint := riMagpieURL(ch.BaseURL)
		if endpoint == "" {
			continue
		}
		key := ch.Credentials.APIKey
		if key == "" && len(ch.Credentials.APIKeys) > 0 {
			key = ch.Credentials.APIKeys[0]
		}
		if key == "" {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			failed = true
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			failed = true
			continue
		}
		data, fields := riMagpieList(body, ch.ID)
		if data == nil {
			failed = true
			continue
		}
		var sizes []int
		for _, v := range data {
			sizes = append(sizes, v.Context)
		}
		sort.Ints(sizes)
		log.Info(ctx, "round_context.magpie", log.Int("channel", ch.ID), log.Int("limits", len(data)), log.String("fields", strings.Join(fields, ",")), log.String("window_sample", fmt.Sprint(sizes[:min(12, len(sizes))])))
		for k, v := range data {
			refs[k] = v
		}
	}
	if failed && len(refs) == 0 {
		log.Warn(ctx, "round_context.magpie_unavailable")
		return
	}
	c.mu.Lock()
	c.values = refs
	c.expires = time.Now().Add(30 * time.Minute)
	c.mu.Unlock()
}
func registerRoundMagpieCatalog(lc fx.Lifecycle, s *RoundInsightService, channels *ChannelService) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	lc.Append(fx.Hook{OnStart: func(context.Context) error {
		go func() {
			defer close(done)
			client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			delay := 2 * time.Second
			for riPreheatWait(ctx, delay) {
				s.magpie.refresh(ctx, channels.GetEnabledChannels(), client)
				delay = 5 * time.Minute
				if len(s.magpie.snapshot()) == 0 {
					delay = time.Minute
				}
			}
		}()
		return nil
	}, OnStop: func(stop context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-stop.Done():
			return stop.Err()
		}
	}})
}
