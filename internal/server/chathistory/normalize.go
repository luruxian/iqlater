// 职责: 把统一消息规范化为固定结构，计算 content_hash 和 prefix_hash 链。
// 关联文件:
//
//	llm/model.go
//
// 注意事项:
//
//	哈希决定客户端回传的历史能否匹配库里的消息，序列化结构和规范化规则一变，旧数据就匹配不上，不要随意修改。
//	reasoning、signature、各类 id、cache_control 不参与哈希；附件不下载，内嵌数据按解码后字节的 sha256。
//	system 里 Claude Code 的 x-anthropic-billing-header 片段不参与哈希，否则每轮第一条 system 都对不上，严格匹配永远失败。
package chathistory

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/looplj/axonhub/llm"
)

// anthropicBillingHeaderPrefix 开头的 system 文本片段由 Claude Code 每次请求重新生成（cch 每次都变），不参与哈希。
const anthropicBillingHeaderPrefix = "x-anthropic-billing-header:"

// hashPart 是参与哈希的固定结构片段，字段顺序即序列化顺序。
type hashPart struct {
	T    string          `json:"t"`
	V    *string         `json:"v,omitempty"`
	Name *string         `json:"name,omitempty"`
	Args json.RawMessage `json:"args,omitempty"`
	SHA  *string         `json:"sha,omitempty"`
	URL  *string         `json:"url,omitempty"`
	FID  *string         `json:"fid,omitempty"`
}

type hashDoc struct {
	Role  string     `json:"role"`
	Parts []hashPart `json:"parts"`
}

// IsAnswer 判断消息是否是模型回答。
func IsAnswer(m llm.Message) bool { return m.Role == "assistant" }

// ContentHash 返回消息规范化后的 sha256，64 位小写十六进制。
func ContentHash(m llm.Message) string {
	role := m.Role
	if role == "developer" {
		role = "system"
	}

	isToolResult := role == "tool"
	doc := hashDoc{Role: role, Parts: []hashPart{}}

	textPart := func(s string) {
		s = normalizeText(s)
		if s == "" || (role == "system" && strings.HasPrefix(s, anthropicBillingHeaderPrefix)) {
			return
		}

		if isToolResult {
			doc.Parts = append(doc.Parts, hashPart{T: "tool_result", V: &s})
		} else {
			doc.Parts = append(doc.Parts, hashPart{T: "text", V: &s})
		}
	}

	if m.Content.Content != nil {
		textPart(*m.Content.Content)
	}

	// MultipleContent 优先，与 MessageContent 的序列化约定一致。
	if len(m.Content.MultipleContent) > 0 {
		doc.Parts = doc.Parts[:0]

		for _, p := range m.Content.MultipleContent {
			if p.Type == "text" {
				if p.Text != nil {
					textPart(*p.Text)
				}

				continue
			}

			doc.Parts = append(doc.Parts, attachmentPart(p))
		}
	}

	for _, tc := range m.ToolCalls {
		name, args := tc.Function.Name, tc.Function.Arguments
		if name == "" && tc.ResponseCustomToolCall != nil {
			name, args = tc.ResponseCustomToolCall.Name, tc.ResponseCustomToolCall.Input
		}

		doc.Parts = append(doc.Parts, hashPart{T: "tool_call", Name: &name, Args: canonicalArgs(args)})
	}

	b, _ := json.Marshal(doc)
	sum := sha256.Sum256(b)

	return hex.EncodeToString(sum[:])
}

// PrefixHashes 返回与 msgs 等长的切片：非回答消息为累积值，回答消息取前一条非回答消息的值。
func PrefixHashes(msgs []llm.Message) []string {
	out := make([]string, len(msgs))
	prev := ""

	for i, m := range msgs {
		if !IsAnswer(m) {
			prev = NextPrefixHash(prev, ContentHash(m))
		}

		out[i] = prev
	}

	return out
}

// NextPrefixHash 返回 sha256(prev + contentHash) 的十六进制。
func NextPrefixHash(prev, contentHash string) string {
	sum := sha256.Sum256([]byte(prev + contentHash))
	return hex.EncodeToString(sum[:])
}

func normalizeText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// canonicalArgs 把参数解析成 JSON 并按键排序重新序列化；解析失败时用原字符串（作为 JSON 字符串）。
func canonicalArgs(args string) json.RawMessage {
	dec := json.NewDecoder(strings.NewReader(args))
	dec.UseNumber()

	var v any
	if err := dec.Decode(&v); err == nil && !dec.More() {
		var buf bytes.Buffer

		// 外层 json.Marshal 会对 RawMessage 做 HTML 转义，这是冻结格式的一部分。
		enc := json.NewEncoder(&buf)

		if enc.Encode(v) == nil {
			return bytes.TrimSpace(buf.Bytes())
		}
	}

	raw, _ := json.Marshal(args)

	return raw
}

// attachmentPart 处理非 text 片段。图片、视频、文档、音频按 sha 或 url；
// 其余类型（如 compaction）按稳定的非 id 载荷参与哈希，不会被丢弃。
func attachmentPart(p llm.MessageContentPart) hashPart {
	switch {
	case p.ImageURL != nil:
		return urlAtt(p.ImageURL.URL)
	case p.VideoURL != nil:
		return urlAtt(p.VideoURL.URL)
	case p.Document != nil:
		if p.Document.URL == "" && p.Document.FileID != "" {
			return hashPart{T: "att", FID: &p.Document.FileID}
		}

		return urlAtt(p.Document.URL)
	case p.InputAudio != nil:
		if p.InputAudio.Data != "" {
			if raw, err := base64.StdEncoding.DecodeString(p.InputAudio.Data); err == nil {
				return shaAtt(raw)
			}

			s := p.InputAudio.Data

			return hashPart{T: "att", V: &s}
		}

		return urlAtt(p.InputAudio.URL)
	case p.Compact != nil:
		s := p.Compact.EncryptedContent
		return hashPart{T: p.Type, V: &s}
	}

	s := ""
	if p.Text != nil {
		s = normalizeText(*p.Text)
	}

	return hashPart{T: p.Type, V: &s}
}

func shaAtt(raw []byte) hashPart {
	sum := sha256.Sum256(raw)
	s := hex.EncodeToString(sum[:])

	return hashPart{T: "att", SHA: &s}
}

func urlAtt(u string) hashPart {
	if raw, ok := decodeDataURL(u); ok {
		return shaAtt(raw)
	}

	return hashPart{T: "att", URL: &u}
}

// decodeDataURL 解出 data: URL 的载荷字节，MIME 不参与。
func decodeDataURL(u string) ([]byte, bool) {
	if len(u) < 5 || !strings.EqualFold(u[:5], "data:") {
		return nil, false
	}

	comma := strings.IndexByte(u, ',')
	if comma < 0 {
		return nil, false
	}

	meta, payload := u[5:comma], u[comma+1:]
	if strings.HasSuffix(strings.ToLower(meta), ";base64") {
		raw, err := base64.StdEncoding.DecodeString(payload)
		if err != nil {
			raw, err = base64.RawStdEncoding.DecodeString(payload)
		}

		if err != nil {
			return nil, false
		}

		return raw, true
	}

	s, err := url.PathUnescape(payload)
	if err != nil {
		return nil, false
	}

	return []byte(s), true
}
