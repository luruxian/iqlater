// 职责: 从统一消息中提取附件，并生成附件在对象存储中的路径。
// 关联文件:
//
//	internal/server/chathistory/normalize.go
//	internal/server/chathistory/objectstore.go
//
// 注意事项:
//
//	对象路径的日期取 createdAt 的 UTC 日期；扩展名只查固定表 mimeExtensions，不依赖系统 MIME 表，未知类型省略。
//	data: URL 的解码复用 normalize.go 的 decodeDataURL，保证与 content_hash 使用同一份载荷。
package chathistory

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/looplj/axonhub/llm"
)

// attachmentRef 是从消息里提取出的一个附件片段。
// 内嵌附件 Data 非空；http(s) 引用的附件只有 URL；
// Status 为 "failed" 的片段无法存储（Error 说明原因），既无 Data 也无 URL。
type attachmentRef struct {
	PartIndex int
	Kind      string // image | file | audio | video
	Direction string // input | output
	MIME      string
	Name      string
	URL       string
	Data      []byte
	Status    string // "" 表示可用，"failed" 表示无法提取内容
	Error     string
}

const refStatusFailed = "failed"

// extractAttachments 按片段顺序提取消息里的图片、文件、音频、视频附件。
// PartIndex 为片段在 MultipleContent 里的下标。无法提取内容的片段以 Status "failed" 返回，不会丢弃。
func extractAttachments(m llm.Message, direction string) []attachmentRef {
	var refs []attachmentRef

	for i, p := range m.Content.MultipleContent {
		var ref attachmentRef

		switch {
		case p.ImageURL != nil:
			ref = refFromURL("image", p.ImageURL.URL, p.ImageURL.MIMEType)
		case p.VideoURL != nil:
			ref = refFromURL("video", p.VideoURL.URL, p.VideoURL.MIMEType)
		case p.Document != nil:
			if p.Document.URL == "" {
				ref = failedRef("file", p.Document.MIMEType, "document has no content, only a provider file id")
			} else {
				ref = refFromURL("file", p.Document.URL, p.Document.MIMEType)
			}

			ref.Name = p.Document.Filename
		case p.InputAudio != nil:
			a := p.InputAudio

			switch {
			case a.Data != "":
				raw, err := base64.StdEncoding.DecodeString(a.Data)
				if err != nil {
					raw, err = base64.RawStdEncoding.DecodeString(a.Data)
				}

				if err != nil {
					ref = failedRef("audio", a.MIMEType, "audio data is not valid base64")
				} else {
					ref = attachmentRef{Kind: "audio", Data: raw, MIME: a.MIMEType}
				}
			case a.URL != "":
				ref = refFromURL("audio", a.URL, a.MIMEType)
			default:
				ref = failedRef("audio", a.MIMEType, "audio has neither data nor url")
			}

			if ref.MIME == "" {
				ref.MIME = audioMIME(a.Format)
			}
		default:
			continue
		}

		ref.PartIndex = i
		ref.Direction = direction
		refs = append(refs, ref)
	}

	return refs
}

func failedRef(kind, declaredMIME, reason string) attachmentRef {
	return attachmentRef{Kind: kind, MIME: declaredMIME, Status: refStatusFailed, Error: reason}
}

// refFromURL 只允许内嵌 data: 和 http(s) URL；无法解码的 data: 或其他协议返回 failed，且不写入 URL。
func refFromURL(kind, u, declaredMIME string) attachmentRef {
	ref := attachmentRef{Kind: kind, MIME: declaredMIME}

	if len(u) >= 5 && strings.EqualFold(u[:5], "data:") {
		raw, ok := decodeDataURL(u)
		if !ok {
			return failedRef(kind, declaredMIME, "data url cannot be decoded")
		}

		ref.Data = raw
		if ref.MIME == "" {
			ref.MIME = dataURLMIME(u)
		}

		return ref
	}

	if lu := strings.ToLower(u); strings.HasPrefix(lu, "http://") || strings.HasPrefix(lu, "https://") {
		ref.URL = u

		return ref
	}

	return failedRef(kind, declaredMIME, "unsupported url scheme")
}

// dataURLMIME 取 data: URL 头部声明的 MIME（去掉参数和 ;base64）。
func dataURLMIME(u string) string {
	comma := strings.IndexByte(u, ',')
	if comma < 5 {
		return ""
	}

	meta, _, _ := strings.Cut(u[5:comma], ";")

	return strings.ToLower(strings.TrimSpace(meta))
}

func audioMIME(format string) string {
	switch strings.ToLower(format) {
	case "":
		return ""
	case "mp3":
		return "audio/mpeg"
	default:
		return "audio/" + strings.ToLower(format)
	}
}

// ObjectKey 返回附件的对象路径：
// attachments/{company}/{project}/{user}/{yyyy-mm-dd}/{conversation}/{message}-{part}.{ext}。
func ObjectKey(companyID, projectID, userID int, createdAt time.Time, convID, msgID uuid.UUID, part int, mimeType string) string {
	key := fmt.Sprintf("attachments/%d/%d/%d/%s/%s/%s-%d",
		companyID, projectID, userID, createdAt.UTC().Format("2006-01-02"), convID, msgID, part)

	if mimeType != "" {
		key += mimeExtensions[normalizeMIME(mimeType)]
	}

	return key
}

// mimeExtensions 是固定的 MIME 到扩展名映射，保证各机器上同一 MIME 得到同一路径。
var mimeExtensions = map[string]string{
	"image/jpeg":       ".jpg",
	"image/png":        ".png",
	"image/gif":        ".gif",
	"image/webp":       ".webp",
	"image/heic":       ".heic",
	"application/pdf":  ".pdf",
	"text/plain":       ".txt",
	"audio/mpeg":       ".mp3",
	"audio/wav":        ".wav",
	"audio/x-wav":      ".wav",
	"audio/ogg":        ".ogg",
	"audio/opus":       ".opus",
	"audio/flac":       ".flac",
	"audio/webm":       ".webm",
	"video/webm":       ".webm",
	"video/mp4":        ".mp4",
	"video/quicktime":  ".mov",
	"application/json": ".json",
	"text/csv":         ".csv",
	"text/markdown":    ".md",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   ".docx",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         ".xlsx",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": ".pptx",
}

func normalizeMIME(m string) string {
	base, _, _ := strings.Cut(m, ";")

	return strings.ToLower(strings.TrimSpace(base))
}
