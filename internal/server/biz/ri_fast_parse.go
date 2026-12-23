// 职责: 对连续请求内重复出现的文本和附件复用分类、计量及媒体元数据，避免反复扫描工具日志和图片。
// 关联文件:
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/ri_media.go
//   internal/server/biz/ri_estimate.go
//   internal/server/biz/ri_fast_parse_test.go
// 注意事项: 一个缓存只供同一项目的一轮请求使用。缓存键仅为摘要，不保留正文、参数、调用 ID 或 gjson 结果。

package biz

import (
	"crypto/sha256"
	"strings"
	"sync"

	"github.com/tidwall/gjson"
)

const riMaxTextEntries = 4096
const riMaxMediaEntries = 256

// Nil receivers use the uncached path. These maps store only value types or
// bounded metadata copied from explicitly recognized attachment fields.
type riParseCache struct {
	mu              sync.RWMutex
	textStats       map[[32]byte]riTextStats
	timings         map[[32]byte]riTiming
	attachments     map[[32]byte]riAttachmentStats
	toolAttachments map[[32]byte][]riAttachmentStats
}

type riTextStats struct {
	opaque, binary bool
	units          int
}

func (s riTextStats) hidden() bool { return s.opaque || s.binary }

type riTiming struct {
	ms int
	ok bool
}

type riAttachmentStats struct {
	kind, name, action, evidence, mime, digest string
	size, w, h, decoded                        int
}

func riAttachmentMetadata(b riBlock) riAttachmentStats {
	return riAttachmentStats{kind: b.Kind, name: strings.Clone(b.Name), action: b.Action, evidence: b.Evidence, mime: strings.Clone(b.MediaType), digest: b.Fingerprint, size: b.Bytes, w: b.Width, h: b.Height, decoded: b.DecodedBytes}
}
func (s riAttachmentStats) block() riBlock {
	return riBlock{Kind: s.kind, Name: s.name, Action: s.action, Evidence: s.evidence, MediaType: s.mime, Fingerprint: s.digest, Bytes: s.size, Width: s.w, Height: s.h, DecodedBytes: s.decoded}
}

func newRIParseCache() *riParseCache {
	return &riParseCache{textStats: make(map[[32]byte]riTextStats), timings: make(map[[32]byte]riTiming), attachments: make(map[[32]byte]riAttachmentStats), toolAttachments: make(map[[32]byte][]riAttachmentStats)}
}

func riParseDigest(s string) [32]byte {
	// Reuse one bounded buffer instead of allocating a new slice for every
	// chunk of a multi-MB data URI. The digest, not that buffer, is retained.
	h := sha256.New()
	var buf [4096]byte
	for len(s) > 0 {
		n := copy(buf[:], s)
		h.Write(buf[:n])
		s = s[n:]
	}
	var d [32]byte
	h.Sum(d[:0])
	return d
}

func (c *riParseCache) measure(text string) riTextStats {
	if text == "" {
		return riTextStats{}
	}
	var key [32]byte
	if c != nil {
		key = riParseDigest(text)
		c.mu.RLock()
		v, ok := c.textStats[key]
		c.mu.RUnlock()
		if ok {
			return v
		}
	}
	v := riTextStats{binary: riBinaryText(text)}
	if !v.binary {
		v.opaque = riOpaqueContent.MatchString(text)
		if !v.opaque {
			v.opaque = riPrivateEnvelope.MatchString(text)
			v.units = riUTF16Length(text)
		}
	}
	if c != nil {
		c.mu.Lock()
		if len(c.textStats) >= riMaxTextEntries {
			clear(c.textStats)
		}
		c.textStats[key] = v
		c.mu.Unlock()
	}
	return v
}

func (c *riParseCache) wallTime(text string) (int, bool) {
	head := text[:min(len(text), scanLimit)]
	if c == nil || head == "" {
		return parseWallTimeMs(head)
	}
	key := riParseDigest(head)
	c.mu.RLock()
	v, ok := c.timings[key]
	c.mu.RUnlock()
	if ok {
		return v.ms, v.ok
	}
	v.ms, v.ok = parseWallTimeMs(head)
	c.mu.Lock()
	if len(c.timings) >= riMaxTextEntries {
		clear(c.timings)
	}
	c.timings[key] = v
	c.mu.Unlock()
	return v.ms, v.ok
}

func (c *riParseCache) attachment(v gjson.Result) (riBlock, bool) {
	if c == nil || len(v.Raw) < 1024 {
		return riAttachment(v)
	}
	key := riParseDigest(v.Raw)
	c.mu.RLock()
	a, ok := c.attachments[key]
	c.mu.RUnlock()
	if ok {
		return a.block(), a.kind != ""
	}
	b, found := riAttachment(v)
	c.mu.Lock()
	if len(c.attachments) >= riMaxMediaEntries {
		clear(c.attachments)
	}
	c.attachments[key] = riAttachmentMetadata(b)
	c.mu.Unlock()
	return b, found
}

func (c *riParseCache) toolMedia(value gjson.Result) []riBlock {
	if c == nil {
		return riToolMedia(value)
	}
	key := riParseDigest(value.Raw)
	c.mu.RLock()
	stats, ok := c.toolAttachments[key]
	c.mu.RUnlock()
	if ok {
		out := make([]riBlock, len(stats))
		for i, s := range stats {
			out[i] = s.block()
		}
		return out
	}
	out := riToolMedia(value)
	if len(out) <= 8 {
		stats = make([]riAttachmentStats, len(out))
		for i, b := range out {
			stats[i] = riAttachmentMetadata(b)
		}
		c.mu.Lock()
		if len(c.toolAttachments) >= riMaxMediaEntries {
			clear(c.toolAttachments)
		}
		c.toolAttachments[key] = stats
		c.mu.Unlock()
	}
	return out
}
