// 职责: 验证附件对象路径格式和从统一消息中提取附件。
// 关联文件:
//
//	internal/server/chathistory/attachments.go
package chathistory

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/llm"
)

func TestObjectKeyFormat(t *testing.T) {
	conv, msg := uuid.New(), uuid.New()
	// 2026-12-02 23:30 +09:00 == 2026-12-02 14:30 UTC
	k := ObjectKey(3, 7, 11, time.Date(2026, 12, 2, 23, 30, 0, 0, time.FixedZone("x", 9*3600)), conv, msg, 2, "image/png")
	require.Equal(t, "attachments/3/7/11/2026-12-02/"+conv.String()+"/"+msg.String()+"-2.png", k)

	// 日期按 UTC：东八区 12-03 01:00 仍是 12-02。
	k = ObjectKey(3, 7, 11, time.Date(2026, 12, 3, 1, 0, 0, 0, time.FixedZone("y", 8*3600)), conv, msg, 0, "image/png")
	require.Contains(t, k, "/2026-12-02/")
}

func TestObjectKeyUnknownMIMEOmitsExtension(t *testing.T) {
	conv, msg := uuid.New(), uuid.New()
	at := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	want := "attachments/1/2/3/2026-12-02/" + conv.String() + "/" + msg.String() + "-0"
	require.Equal(t, want, ObjectKey(1, 2, 3, at, conv, msg, 0, "application/x-no-such-type"))
	require.Equal(t, want, ObjectKey(1, 2, 3, at, conv, msg, 0, ""))
}

func TestExtractAttachments(t *testing.T) {
	raw := []byte("png-bytes")
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)
	text := "hello"
	pdf := []byte("%PDF-1")
	audio := []byte("wavdata")

	m := llm.Message{
		Role: "user",
		Content: llm.MessageContent{MultipleContent: []llm.MessageContentPart{
			{Type: "text", Text: &text},
			{Type: "image_url", ImageURL: &llm.ImageURL{URL: dataURL}},
			{Type: "image_url", ImageURL: &llm.ImageURL{URL: "https://example.com/a.jpg", MIMEType: "image/jpeg"}},
			{Type: "document", Document: &llm.DocumentURL{
				URL: "data:application/pdf;base64," + base64.StdEncoding.EncodeToString(pdf), Filename: "a.pdf",
			}},
			{Type: "input_audio", InputAudio: &llm.InputAudio{Format: "wav", Data: base64.StdEncoding.EncodeToString(audio)}},
			{Type: "video_url", VideoURL: &llm.VideoURL{URL: "https://example.com/v.mp4", MIMEType: "video/mp4"}},
		}},
	}

	got := extractAttachments(m, "input")
	require.Len(t, got, 5)

	require.Equal(t, attachmentRef{PartIndex: 1, Kind: "image", Direction: "input", MIME: "image/png", Data: raw}, got[0])
	require.Equal(t, attachmentRef{PartIndex: 2, Kind: "image", Direction: "input", MIME: "image/jpeg", URL: "https://example.com/a.jpg"}, got[1])
	require.Equal(t, attachmentRef{PartIndex: 3, Kind: "file", Direction: "input", MIME: "application/pdf", Name: "a.pdf", Data: pdf}, got[2])
	require.Equal(t, "audio", got[3].Kind)
	require.Equal(t, 4, got[3].PartIndex)
	require.Equal(t, audio, got[3].Data)
	require.Equal(t, "audio/wav", got[3].MIME)
	require.Equal(t, attachmentRef{PartIndex: 5, Kind: "video", Direction: "input", MIME: "video/mp4", URL: "https://example.com/v.mp4"}, got[4])

	require.Empty(t, extractAttachments(llm.Message{Role: "user", Content: llm.MessageContent{Content: &text}}, "output"))
}
