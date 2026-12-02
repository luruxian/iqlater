// 职责: 从统一消息中提取附件、生成对象路径，并在写入事务里存储新增消息的附件（内嵌上传、URL 写 pending）。
// 关联文件:
//   internal/server/chathistory/writer_apply.go
//   internal/server/chathistory/attachments_pending.go
//   internal/server/chathistory/normalize.go
//   internal/server/chathistory/objectstore.go
//   internal/ent/schema/chat_attachment.go
// 注意事项:
//   对象路径的日期取 createdAt 的 UTC 日期；扩展名只查固定表 mimeExtensions，不依赖系统 MIME 表，未知类型省略。
//   data: URL 的解码复用 normalize.go 的 decodeDataURL，保证与 content_hash 使用同一份载荷。
//   InTx 只返回数据库错误：上传失败（含熔断）记 failed，不能让 MinIO 故障把事件送进死信。
//   MessageRow.Msg 的片段切片与事件共用底层数组，替换成引用前必须先复制，否则归档和整批重试看到的是改过的消息。
//   InTx 里不计指标：事务可能回滚重试，failed 数由 writer 在提交后计入 attachment_failures_total。

package chathistory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"  // register for image.DecodeConfig
	_ "image/jpeg" // register for image.DecodeConfig
	_ "image/png"  // register for image.DecodeConfig
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/migrate"
	"github.com/looplj/axonhub/internal/log"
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

// Attachment row statuses (chat_attachments.status).
const (
	attachmentPending = "pending"
	attachmentStored  = "stored"
	attachmentSkipped = "skipped"
	attachmentFailed  = "failed"

	// maxErrorBytes bounds the error column; reasons are short, this only guards against huge upstream messages.
	maxErrorBytes = 1024
)

// attachments is the AttachmentStage that stores attachments in the object store.
type attachments struct {
	store   ObjectStore
	fetcher *Fetcher
	bucket  string
	m       *Metrics
	client  *ent.Client // used outside the batch transaction (AfterCommit, SweepPending)
	now     func() time.Time
}

// newAttachments returns the attachment stage. client serves AfterCommit and SweepPending; fetcher downloads URL
// attachments after commit, and production callers must build it with allowPrivate=false.
func newAttachments(client *ent.Client, store ObjectStore, fetcher *Fetcher, cfg Config, m *Metrics) *attachments {
	if m == nil {
		m, _ = NewMetrics(nil)
	}

	return &attachments{client: client, store: store, fetcher: fetcher, bucket: cfg.ObjectStore.Bucket, m: m, now: time.Now}
}

// InTx stores the attachments of the inserted messages: embedded data is uploaded now (stored or failed), URL
// attachments become pending rows for AfterCommit, unusable parts become failed rows. Each attachment part is
// replaced by its attachment_id reference. Only database errors are returned.
func (a *attachments) InTx(ctx context.Context, tx *ent.Tx, ev *Event, inserted []*MessageRow) error {
	for _, row := range inserted {
		refs := extractAttachments(row.Msg, attachmentDirection(row))
		if len(refs) == 0 {
			continue
		}

		parts := slices.Clone(row.Msg.Content.MultipleContent)
		creates := make([]*ent.ChatAttachmentCreate, 0, len(refs))

		for _, ref := range refs {
			id, err := uuid.NewV7()
			if err != nil {
				return fmt.Errorf("new attachment id: %w", err)
			}

			creates = append(creates, a.inTxRow(ctx, tx, ev, row, ref, id))
			parts[ref.PartIndex] = attachmentRefPart(ref.Kind, id)
		}

		if err := tx.ChatAttachment.CreateBulk(creates...).Exec(ctx); err != nil {
			return fmt.Errorf("insert attachments: %w", err)
		}

		row.Msg.Content.MultipleContent = parts
	}

	return nil
}

// inTxRow builds the record of one attachment, uploading embedded data.
func (a *attachments) inTxRow(ctx context.Context, tx *ent.Tx, ev *Event, row *MessageRow, ref attachmentRef, id uuid.UUID) *ent.ChatAttachmentCreate {
	t := migrate.ChatAttachmentsTable
	c := tx.ChatAttachment.Create().
		SetID(id).
		SetProjectID(ev.ProjectID).
		SetMessageID(row.ID).
		SetPartIndex(int32(ref.PartIndex)).
		SetKind(ref.Kind).
		SetDirection(ref.Direction)

	if ref.Name != "" {
		c.SetOriginalName(cleanText(ref.Name))
	}

	switch {
	case ref.Status == refStatusFailed:
		setOpt(c.SetMimeType, fitColumn(t, "mime_type", normalizeMIME(ref.MIME)))
		return c.SetStatus(attachmentFailed).SetError(errorText(ref.Error))
	case ref.URL != "":
		setOpt(c.SetMimeType, fitColumn(t, "mime_type", normalizeMIME(ref.MIME)))
		return c.SetStatus(attachmentPending).SetSourceURL(cleanText(ref.URL))
	}

	mimeType := contentMIME(ref.MIME, "", ref.Data)
	setOpt(c.SetMimeType, fitColumn(t, "mime_type", mimeType))

	created := row.CreatedAt
	if created.IsZero() {
		created = orNow(ev.FinishedAt)
	}

	key := ObjectKey(ev.CompanyID, ev.ProjectID, ev.UserID, created, row.ConversationID, row.ID, ref.PartIndex, mimeType)
	if err := a.store.Put(ctx, key, ref.Data, mimeType); err != nil {
		log.Warn(ctx, "failed to upload chat history attachment",
			log.String("attachment_id", id.String()), log.Int("project_id", ev.ProjectID), log.Cause(err))

		return c.SetStatus(attachmentFailed).SetError(errorText(err.Error()))
	}

	setStoredFields(c.Mutation(), a.bucket, key, ref.Kind, ref.Data)

	return c.SetStatus(attachmentStored)
}

// storedObjectSetter is the part of a create or update mutation that records an uploaded object.
type storedObjectSetter interface {
	SetSizeBytes(int64)
	SetSha256(string)
	SetBucket(string)
	SetObjectKey(string)
	SetWidth(int32)
	SetHeight(int32)
}

func setStoredFields(m storedObjectSetter, bucket, key, kind string, data []byte) {
	t := migrate.ChatAttachmentsTable
	sum := sha256.Sum256(data)

	m.SetSizeBytes(int64(len(data)))
	m.SetSha256(hex.EncodeToString(sum[:]))
	m.SetObjectKey(fitColumn(t, "object_key", key))

	if bucket != "" {
		m.SetBucket(fitColumn(t, "bucket", bucket))
	}

	if w, h, ok := imageSize(kind, data); ok {
		m.SetWidth(w)
		m.SetHeight(h)
	}
}

// imageSize reads the dimensions from a PNG, JPEG or GIF header; other formats report false.
func imageSize(kind string, data []byte) (int32, int32, bool) {
	if kind != "image" {
		return 0, 0, false
	}

	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > math.MaxInt32 || cfg.Height > math.MaxInt32 {
		return 0, 0, false
	}

	return int32(cfg.Width), int32(cfg.Height), true
}

// contentMIME picks the declared MIME, then the server's Content-Type, then a sniffed type.
func contentMIME(declared, served string, data []byte) string {
	for _, m := range []string{declared, served} {
		if m = normalizeMIME(m); m != "" && m != "application/octet-stream" {
			return m
		}
	}

	return normalizeMIME(http.DetectContentType(data))
}

// errorText cleans and bounds a reason for the error column.
func errorText(s string) string {
	return truncateUTF8(cleanText(s), maxErrorBytes)
}

// attachmentIDs returns the attachment row IDs that InTx put into m's content parts.
func attachmentIDs(m llm.Message) []uuid.UUID {
	var ids []uuid.UUID

	for _, p := range m.Content.MultipleContent {
		if s, ok := p.TransformerMetadata[attachmentIDKey].(string); ok {
			if id, err := uuid.Parse(s); err == nil {
				ids = append(ids, id)
			}
		}
	}

	return ids
}
