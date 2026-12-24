// 职责: 识别多协议附件和不透明块，安全提取媒体元数据，禁止网络读取。
// 关联文件:
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/ri_media_test.go
// 注意事项: 仅解码有上限的图片头；不保存 URL、文件路径、原始数据及隐藏推理。

package biz

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"regexp"
	"strings"

	"github.com/tidwall/gjson"
)

var riBinaryMarker = regexp.MustCompile(`(?i)data:[^,\s]{0,128};base64,|"(?:file_data|input_audio|audio_url|video_url|inline_data|inlineData|image_url|file_url|image_base64|b64_json|base64|image_data|imageData|binary|blob)\\*"\s*:|"type\\*"\s*:\s*\\*"(?:(?:in|out)put_)?(?:file|document|video|audio|image|base64|redacted_thinking)\\*"|"(?:mime_?type|media_?type)\\*"\s*:\s*\\*"(?:image|audio|video)/|"data\\*"\s*:\s*\\*"[a-z0-9+/_-]+=+\\*"`)

// A serialized tool result can contain a bare payload several JSON levels deep,
// without a MIME type or data: prefix. Never decode unbounded data to detect it.
func riBinaryText(text string) bool {
	if strings.ContainsAny(text, `";`) && riBinaryMarker.MatchString(text) {
		return true
	}
	// Long identifiers, separator lines and URLs are common in tool logs.
	// Require an actual encoded value, not an arbitrary run inside prose.
	for i := 0; i+96 <= len(text); i++ {
		if !riBase64Byte(text[i]) {
			continue
		}
		start := i
		for i < len(text) && riBase64Byte(text[i]) {
			i++
		}
		if i-start < 96 {
			continue
		}
		for i < len(text) && text[i] == '=' {
			i++
		}
		if start > 0 && text[start-1] != '"' || i < len(text) && text[i] != '"' && text[i] != '\\' {
			continue
		}
		value := text[start:i]
		if _, valid := riBase64Size(value); !valid {
			continue
		}
		if strings.HasSuffix(value, "=") || strings.ContainsAny(value, "+/") || strings.ContainsAny(value, "0123456789") && strings.ContainsAny(value, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			return true
		}
		if start > 0 && strings.HasSuffix(strings.TrimSpace(strings.TrimRight(text[:start-1], `\`)), ":") {
			return true
		}
	}
	return false
}

func riBase64Byte(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/' || c == '-' || c == '_'
}

func riFingerprint(s string) string {
	h := sha256.New()
	for len(s) > 0 {
		n := min(len(s), 4096)
		h.Write([]byte(s[:n]))
		s = s[n:]
	}
	return hex.EncodeToString(h.Sum(nil))
}
func riOpaqueBlock(v gjson.Result, reason string) riBlock {
	return riBlock{Kind: "opaque", Action: "withheld", Evidence: reason, Bytes: len(v.Raw), Fingerprint: riFingerprint(v.Raw), Raw: v.Raw}
}

func riMediaOrUnknown(v gjson.Result) riBlock {
	if b, ok := riAttachment(v); ok {
		return b
	}
	typ := strings.ToLower(v.Get("type").String())
	b := riBlock{Kind: "other", Action: "unsupported", Evidence: "unknown_structure", Bytes: len(v.Raw), Fingerprint: riFingerprint(v.Raw), Raw: v.Raw}
	if typ != "" {
		b.Evidence = "unknown_content_type"
		b.Name = riSafeName(typ)
	}
	return b
}
func riAttachment(v gjson.Result) (riBlock, bool) {
	typ := strings.ToLower(v.Get("type").String())
	var k string
	switch typ {
	case "tool_use", "server_tool_use", "mcp_tool_use", "tool_result", "mcp_tool_result", "function_call", "custom_tool_call", "function_call_output", "custom_tool_call_output":
		return riBlock{}, false
	case "reasoning", "thinking", "redacted_thinking", "encrypted_reasoning", "analysis", "reasoning_text", "reasoning_content", "thought", "thinking_delta":
		return riOpaqueBlock(v, "hidden_reasoning"), true
	case "image", "input_image", "output_image", "image_url", "image_base64", "image_generation_call":
		k = "image"
	case "file", "input_file", "output_file", "document", "file_url", "file_data", "attachment", "input_document", "pdf":
		k = "file"
	case "audio", "input_audio", "output_audio", "audio_url":
		k = "audio"
	case "video", "input_video", "output_video", "video_url":
		k = "video"
	default:
		switch {
		case v.Get("encrypted_content").Exists() || v.Get("thinking").Exists() || v.Get("reasoning_content").Exists() || v.Get("thought").Bool():
			return riOpaqueBlock(v, "hidden_reasoning"), true
		case v.Get("image_url").Exists() || v.Get("image_base64").Exists():
			k = "image"
		case v.Get("input_audio").Exists() || v.Get("audio_url").Exists():
			k = "audio"
		case v.Get("video_url").Exists():
			k = "video"
		case v.Get("file_data").Exists() || v.Get("file_id").Exists() || v.Get("file_url").Exists() || v.Get("inlineData").Exists() || v.Get("inline_data").Exists():
			k = "file"
		case typ == "base64" || v.Get("b64_json").Exists():
			return riOpaqueBlock(v, "binary_payload"), true
		default:
			text := v.Get("text")
			if v.Type == gjson.String {
				text = v
			}
			if text.Type != gjson.String || !strings.EqualFold(text.Str[:min(5, len(text.Str))], "data:") || !riBinaryMarker.MatchString(text.Str[:min(160, len(text.Str))]) {
				return riBlock{}, false
			}
			k = "file"
		}
	}
	return riMakeMedia(v, k), true
}

// Restrict reported MIME types to a whitelist. A custom value can be a URL or token.
func riMediaMIME(s string) string {
	if len(s) > 80 {
		return ""
	}
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif", "image/heic", "image/bmp", "image/svg+xml", "image/tiff", "audio/mpeg", "audio/mp4", "audio/wav", "audio/ogg", "audio/webm", "audio/flac", "audio/pcm", "video/mp4", "video/webm", "video/quicktime", "video/mpeg", "application/pdf", "application/octet-stream", "application/zip", "application/json", "text/plain", "text/csv", "text/markdown":
		return s
	case "image/jpg":
		return "image/jpeg"
	case "mp3":
		return "audio/mpeg"
	case "wav", "flac", "pcm", "ogg":
		return "audio/" + s
	}
	return ""
}
func riMakeMedia(v gjson.Result, k string) riBlock {
	b := riBlock{Kind: k, Bytes: len(v.Raw), Action: "attachment", Evidence: "media_block", Raw: v.Raw}
	var data, ref string
	switch v.Type {
	case gjson.String:
		ref = v.Str
	default:
		// Read each level once; repeated gjson.Get on a data URI can scan megabytes per missing key.
		var walk func(gjson.Result, int)
		walk = func(obj gjson.Result, depth int) {
			if depth > 2 || !obj.IsObject() {
				return
			}
			obj.ForEach(func(key, p gjson.Result) bool {
				switch key.Str {
				case "media_type", "mime_type", "mimeType", "format":
					if m := riMediaMIME(p.Str); m != "" {
						b.MediaType = m
					}
				case "data", "b64_json", "image_base64", "file_data", "result":
					if p.Type == gjson.String {
						data = p.Str
					}
				case "text", "url", "image_url", "file_url", "video_url", "audio_url", "file_id", "id", "uri":
					if p.Type == gjson.String && (ref == "" || key.Str != "id") {
						ref = p.Str
					} else if p.IsObject() {
						walk(p, depth+1)
					}
				case "source", "inlineData", "inline_data", "input_audio", "input_video", "file", "audio", "video", "image":
					walk(p, depth+1)
				}
				return true
			})
		}
		walk(v, 0)
	}
	payload := data
	if payload == "" {
		payload = ref
	}
	if payload == "" {
		payload = v.Raw
	}
	if strings.EqualFold(payload[:min(5, len(payload))], "data:") {
		if h, _, ok := strings.Cut(payload[:min(160, len(payload))], ","); ok {
			m, _, _ := strings.Cut(h[5:], ";")
			b.MediaType = riMediaMIME(m)
			if strings.HasSuffix(strings.ToLower(h), ";base64") {
				data = payload[len(h)+1:]
				payload = data
			} else {
				data = ""
			}
		}
	} else if strings.Contains(payload[:min(16, len(payload))], "://") {
		data = ""
	}
	b.Fingerprint = riFingerprint(payload)
	if head, _, _ := strings.Cut(b.MediaType, "/"); head == "image" || head == "audio" || head == "video" {
		b.Kind = head
	}
	if data != "" {
		b.Evidence = "inline_base64"
		if n, ok := riBase64Size(data); ok {
			b.DecodedBytes = n
			if b.Kind == "image" {
				b.Width, b.Height = riImageDimensions(data)
			}
		} else {
			b.Evidence = "invalid_base64"
		}
	} else if ref != "" {
		b.Evidence = "media_reference"
	}
	return b
}
func riBase64Size(data string) (int, bool) {
	n := len(data)
	raw := n
	for raw > 0 && data[raw-1] == '=' {
		raw--
	}
	if raw < 2 || raw%4 == 1 || n-raw > 2 || (raw != n && n%4 != 0) {
		return 0, false
	}
	for i := 0; i < raw; i++ {
		if !riBase64Byte(data[i]) {
			return 0, false
		}
	}
	return raw * 3 / 4, true
}
func riImageDimensions(data string) (int, int) {
	// A large EXIF / ICC header is not a reason to decode the entire attachment.
	head := data[:min(len(data), 32768)]
	head = strings.TrimRight(head, "=")
	enc := base64.RawStdEncoding
	if strings.ContainsAny(head, "-_") {
		enc = base64.RawURLEncoding
	}
	buf, err := enc.DecodeString(head)
	if err != nil {
		return 0, 0
	}
	w, h := 0, 0
	if len(buf) >= 30 && string(buf[:4]) == "RIFF" && string(buf[8:12]) == "WEBP" {
		switch string(buf[12:16]) {
		case "VP8X":
			w = 1 + int(binary.LittleEndian.Uint32(buf[24:28])&0xffffff)
			h = 1 + int(buf[27]) + int(buf[28])<<8 + int(buf[29])<<16
		case "VP8L":
			if buf[20] == 0x2f {
				v := binary.LittleEndian.Uint32(buf[21:25])
				w = 1 + int(v&0x3fff)
				h = 1 + int((v>>14)&0x3fff)
			}
		case "VP8 ":
			if string(buf[23:26]) == "\x9d\x01\x2a" {
				w = int(binary.LittleEndian.Uint16(buf[26:28]) & 0x3fff)
				h = int(binary.LittleEndian.Uint16(buf[28:30]) & 0x3fff)
			}
		}
	} else if c, _, err := image.DecodeConfig(bytes.NewReader(buf)); err == nil {
		w, h = c.Width, c.Height
	}
	if w <= 0 || h <= 0 || w > 1<<24 || h > 1<<24 {
		return 0, 0
	}
	return w, h
}
func riToolMedia(value gjson.Result) []riBlock {
	var out []riBlock
	var walk func(gjson.Result, int)
	walk = func(part gjson.Result, depth int) {
		if depth > 5 {
			return
		}
		if part.IsArray() {
			part.ForEach(func(_, p gjson.Result) bool { walk(p, depth+1); return true })
			return
		}
		if b, ok := riAttachment(part); ok {
			b.Action = "tool_attachment"
			out = append(out, b)
			return
		}
		if part.IsObject() {
			if text := part.Get("text"); text.Type == gjson.String && riBinaryText(text.Str) {
				walk(text, depth+1)
				return
			}
			if content := part.Get("content"); content.Exists() {
				walk(content, depth+1)
				return
			}
			if typ := part.Get("type").String(); typ != "" && typ != "text" && typ != "input_text" && typ != "output_text" {
				out = append(out, riMediaOrUnknown(part))
			}
		}
		if part.Type == gjson.String && riBinaryText(part.Str) {
			if gjson.Valid(part.Str) {
				start := len(out)
				walk(gjson.Parse(part.Str), depth+1)
				if start != len(out) {
					return
				}
			}
			out = append(out, riOpaqueBlock(part, "binary_payload"))
		}
	}
	walk(value, 0)
	return out
}
