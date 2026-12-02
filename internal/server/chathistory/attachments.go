// 职责: 从统一消息中提取附件，并生成附件在对象存储中的路径。
// 关联文件:
//
//	internal/server/chathistory/normalize.go
//	internal/server/chathistory/objectstore.go
//
// 注意事项:
//
//	对象路径的日期取 createdAt 的 UTC 日期；扩展名取 mime.ExtensionsByType 的第一个，取不到时省略。
//	data: URL 的解码复用 normalize.go 的 decodeDataURL，保证与 content_hash 使用同一份载荷。
package chathistory

import (
	"encoding/base64"
	"fmt"
	"mime"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/looplj/axonhub/llm"
)

// attachmentRef 是从消息里提取出的一个附件片段。
// 内嵌附件 Data 非空；http(s) 引用的附件只有 URL。
type attachmentRef struct {
	PartIndex int
	Kind      string // image | file | audio | video
	Direction string // input | output
	MIME      string
	Name      string
	URL       string
	Data      []byte
}

// extractAttachments 按片段顺序提取消息里的图片、文件、音频、视频附件。
// PartIndex 为片段在 MultipleContent 里的下标。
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
				continue // 仅有 provider file_id，没有可存的内容。
			}

			ref = refFromURL("file", p.Document.URL, p.Document.MIMEType)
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
					continue
				}

				ref = attachmentRef{Kind: "audio", Data: raw, MIME: a.MIMEType}
			case a.URL != "":
				ref = refFromURL("audio", a.URL, a.MIMEType)
			default:
				continue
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

func refFromURL(kind, u, declaredMIME string) attachmentRef {
	ref := attachmentRef{Kind: kind, MIME: declaredMIME}

	if raw, ok := decodeDataURL(u); ok {
		ref.Data = raw
		if ref.MIME == "" {
			ref.MIME = dataURLMIME(u)
		}

		return ref
	}

	ref.URL = u

	return ref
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
		if exts, err := mime.ExtensionsByType(mimeType); err == nil && len(exts) > 0 {
			key += exts[0]
		}
	}

	return key
}
