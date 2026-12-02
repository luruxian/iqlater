// 职责: 在 PostgreSQL 上验证附件阶段的事务内部分：内嵌附件上传、URL 附件写 pending、只处理新增消息、content 只存引用。
// 关联文件:
//   internal/server/chathistory/attachments.go
//   internal/server/chathistory/writer_apply.go
//   internal/server/chathistory/writer_pg_test.go
// 注意事项:
//   走完整的 WriteBatch 路径；需要观察 pending 状态时用 inTxOnly 包装，跳过 AfterCommit。

package chathistory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/chatattachment"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
	"github.com/looplj/axonhub/llm"
)

// recordingStore records Put calls; err, when set, fails every call.
type recordingStore struct {
	mu   sync.Mutex
	puts []recordedPut
	err  error
}

type recordedPut struct {
	key, contentType string
	body             []byte
}

func (s *recordingStore) Put(_ context.Context, key string, body []byte, contentType string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.err != nil {
		return s.err
	}

	s.puts = append(s.puts, recordedPut{key: key, contentType: contentType, body: bytes.Clone(body)})

	return nil
}

func (s *recordingStore) calls() []recordedPut {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.puts)
}

// inTxOnly runs the real InTx but records the pending IDs instead of downloading them, like a crash after commit.
type inTxOnly struct {
	*attachments

	mu      sync.Mutex
	pending []uuid.UUID
}

func (s *inTxOnly) AfterCommit(_ context.Context, ids []uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.pending = append(s.pending, ids...)
}

const testBucket = "chat-test"

func attConfig() Config {
	cfg := DefaultConfig()
	cfg.ObjectStore.Bucket = testBucket

	return cfg
}

// loopbackFetcher only allows 127.0.0.1, so httptest servers are reachable and nothing else is.
func loopbackFetcher(maxBytes int64) *Fetcher {
	return newFetcherWithAllow(2*time.Second, maxBytes, func(a netip.Addr) bool { return a == netip.MustParseAddr("127.0.0.1") })
}

// useStage replaces the env's writer with one using stage.
func (e *writerEnv) useStage(stage AttachmentStage) {
	e.w = NewWriter(e.client, stage, e.spill, nil, e.m, func(context.Context) string { return "USD" })
	e.w.backoff = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
}

func (e *writerEnv) attachments() []*ent.ChatAttachment {
	e.t.Helper()

	return e.client.ChatAttachment.Query().Order(ent.Asc(chatattachment.FieldPartIndex), ent.Asc(chatattachment.FieldID)).AllX(e.ctx)
}

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})

	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))

	return buf.Bytes()
}

func dataURL(mime string, b []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(b)
}

func text(s string) llm.MessageContentPart { return llm.MessageContentPart{Type: "text", Text: &s} }

func imagePart(u string) llm.MessageContentPart {
	return llm.MessageContentPart{Type: "image_url", ImageURL: &llm.ImageURL{URL: u}}
}

func partsMsg(role string, parts ...llm.MessageContentPart) llm.Message {
	return llm.Message{Role: role, Content: llm.MessageContent{MultipleContent: parts}}
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// storedParts decodes the content column of message id.
func (e *writerEnv) storedParts(id uuid.UUID) (string, []map[string]any) {
	e.t.Helper()

	m := e.client.ChatMessage.GetX(e.ctx, id)
	raw, err := json.Marshal(m.Content)
	require.NoError(e.t, err)

	var parts []map[string]any
	require.NoError(e.t, json.Unmarshal(raw, &parts))

	return string(raw), parts
}

func TestAttachmentsInTxEmbeddedStoredURLPending(t *testing.T) {
	e := newWriterEnv(t)
	store := &recordingStore{}
	stage := &inTxOnly{attachments: newAttachments(e.client, store, loopbackFetcher(1<<20), attConfig(), e.m)}
	e.useStage(stage)

	img := testPNG(t, 3, 2)
	ev := e.event(e.ts.A, "att-1", []llm.Message{
		partsMsg("user", text("look"), imagePart(dataURL("image/png", img)), imagePart("http://127.0.0.1:1/a.png")),
	}, "ok")
	e.write(ev)

	atts := e.attachments()
	require.Len(t, atts, 2)

	msg := e.client.ChatMessage.GetX(e.ctx, atts[0].MessageID)
	require.Equal(t, "user", msg.Role)

	stored, pending := atts[0], atts[1]
	require.Equal(t, "stored", stored.Status)
	require.EqualValues(t, 1, stored.PartIndex)
	require.Equal(t, "image", stored.Kind)
	require.Equal(t, "input", stored.Direction)
	require.Equal(t, e.ts.A.Project.ID, stored.ProjectID)
	require.Equal(t, "image/png", *stored.MimeType)
	require.EqualValues(t, len(img), *stored.SizeBytes)
	require.Equal(t, sha(img), *stored.Sha256)
	require.Equal(t, testBucket, *stored.Bucket)
	require.EqualValues(t, 3, *stored.Width)
	require.EqualValues(t, 2, *stored.Height)
	require.Nil(t, stored.SourceURL)

	wantKey := ObjectKey(ev.CompanyID, ev.ProjectID, ev.UserID, msg.CreatedAt, msg.ConversationID, msg.ID, 1, "image/png")
	require.Equal(t, wantKey, *stored.ObjectKey)

	puts := store.calls()
	require.Len(t, puts, 1)
	require.Equal(t, wantKey, puts[0].key)
	require.Equal(t, "image/png", puts[0].contentType)
	require.Equal(t, img, puts[0].body)

	require.Equal(t, "pending", pending.Status)
	require.EqualValues(t, 2, pending.PartIndex)
	require.Equal(t, "http://127.0.0.1:1/a.png", *pending.SourceURL)
	require.Nil(t, pending.ObjectKey)
	require.Equal(t, []uuid.UUID{pending.ID}, stage.pending)

	raw, parts := e.storedParts(msg.ID)
	require.NotContains(t, raw, "base64")
	require.NotContains(t, raw, "127.0.0.1")
	require.Len(t, parts, 3)
	require.Equal(t, "text", parts[0]["type"])
	require.Equal(t, map[string]any{"type": "image", "attachment_id": stored.ID.String()}, parts[1])
	require.Equal(t, map[string]any{"type": "image", "attachment_id": pending.ID.String()}, parts[2])
}

func TestAttachmentsOnlyForInsertedMessages(t *testing.T) {
	e := newWriterEnv(t)
	store := &recordingStore{}
	e.useStage(newAttachments(e.client, store, loopbackFetcher(1<<20), attConfig(), e.m))

	img := dataURL("image/png", testPNG(t, 1, 1))
	first := partsMsg("user", text("look"), imagePart(img))

	e.write(e.event(e.ts.A, "att-2", []llm.Message{first}, "a cat"))
	e.write(e.event(e.ts.A, "att-2", []llm.Message{first, asstMsg("a cat"), userMsg("thanks")}, "welcome"))

	require.Len(t, store.calls(), 1)
	require.Len(t, e.attachments(), 1)

	_, msgs, _, _ := e.counts()
	require.Equal(t, 4, msgs)
}

func TestAttachmentsUploadFailureDoesNotFailEvent(t *testing.T) {
	e := newWriterEnv(t)
	store := &recordingStore{err: errors.New("minio down")}
	e.useStage(newAttachments(e.client, store, loopbackFetcher(1<<20), attConfig(), e.m))

	e.write(e.event(e.ts.A, "att-3", []llm.Message{partsMsg("user", imagePart(dataURL("image/png", testPNG(t, 1, 1))))}, "ok"))

	convs, msgs, reqs, _ := e.counts()
	require.Equal(t, 1, convs)
	require.Equal(t, 2, msgs)
	require.Equal(t, 1, reqs)
	require.Empty(t, e.deadLines())

	atts := e.attachments()
	require.Len(t, atts, 1)
	require.Equal(t, "failed", atts[0].Status)
	require.Contains(t, *atts[0].Error, "minio down")
	require.Nil(t, atts[0].ObjectKey)
	require.EqualValues(t, 1, e.sum("chat_history_attachment_failures_total", ""))
}

func TestAttachmentsContentHoldsOnlyRefs(t *testing.T) {
	e := newWriterEnv(t)
	store := &recordingStore{}
	e.useStage(newAttachments(e.client, store, loopbackFetcher(1<<20), attConfig(), e.m))

	img := testPNG(t, 4, 4)
	payload := base64.StdEncoding.EncodeToString(img)
	audio := base64.StdEncoding.EncodeToString([]byte("RIFF-audio-bytes"))
	user := partsMsg("user", text("hi"), imagePart(dataURL("image/png", img)),
		llm.MessageContentPart{Type: "input_audio", InputAudio: &llm.InputAudio{Data: audio, Format: "wav"}})
	ev := e.event(e.ts.A, "att-4", []llm.Message{user}, "ok")
	e.write(ev)

	// The event itself (archived after commit) keeps its original parts.
	require.Equal(t, "image_url", ev.Messages[0].Content.MultipleContent[1].Type)
	require.Equal(t, dataURL("image/png", img), ev.Messages[0].Content.MultipleContent[1].ImageURL.URL)
	require.Equal(t, audio, ev.Messages[0].Content.MultipleContent[2].InputAudio.Data)
	require.Nil(t, ev.Messages[0].Content.MultipleContent[1].TransformerMetadata)

	atts := e.attachments()
	require.Len(t, atts, 2)

	raw, parts := e.storedParts(atts[0].MessageID)
	require.NotContains(t, raw, payload)
	require.NotContains(t, raw, audio)
	require.NotContains(t, raw, "data:")
	require.Equal(t, map[string]any{"type": "image", "attachment_id": atts[0].ID.String()}, parts[1])
	require.Equal(t, map[string]any{"type": "audio", "attachment_id": atts[1].ID.String()}, parts[2])
	require.Equal(t, "audio/wav", *atts[1].MimeType)
	require.Nil(t, atts[1].Width)

	for _, p := range store.calls() {
		require.True(t, strings.HasPrefix(p.key, "attachments/"))
	}
}

func TestAttachmentsOutputImageStored(t *testing.T) {
	e := newWriterEnv(t)
	store := &recordingStore{}
	e.useStage(newAttachments(e.client, store, loopbackFetcher(1<<20), attConfig(), e.m))

	img := testPNG(t, 5, 7)
	ev := e.event(e.ts.A, "att-5", []llm.Message{userMsg("draw a dot")}, "")
	out := partsMsg("assistant", text("here"), imagePart(dataURL("image/png", img)))
	ev.Output = &out
	ev.OutputMessageID = uuid.Must(uuid.NewV7())
	ev.OutputStatus = OutputCompleted
	e.write(ev)

	atts := e.attachments()
	require.Len(t, atts, 1)
	require.Equal(t, ev.OutputMessageID, atts[0].MessageID)
	require.Equal(t, "output", atts[0].Direction)
	require.Equal(t, "stored", atts[0].Status)
	require.EqualValues(t, 5, *atts[0].Width)

	msg := e.client.ChatMessage.GetX(e.ctx, ev.OutputMessageID)
	require.Equal(t, ObjectKey(ev.CompanyID, ev.ProjectID, ev.UserID, msg.CreatedAt, msg.ConversationID, msg.ID, 1, "image/png"),
		*atts[0].ObjectKey)

	raw, parts := e.storedParts(ev.OutputMessageID)
	require.NotContains(t, raw, "base64")
	require.Equal(t, map[string]any{"type": "image", "attachment_id": atts[0].ID.String()}, parts[1])
}

func TestAttachmentsFailedRefRecorded(t *testing.T) {
	e := newWriterEnv(t)
	store := &recordingStore{}
	e.useStage(newAttachments(e.client, store, loopbackFetcher(1<<20), attConfig(), e.m))

	doc := llm.MessageContentPart{Type: "document", Document: &llm.DocumentURL{FileID: "file-abc", Filename: "report.pdf", MIMEType: "application/pdf"}}
	e.write(e.event(e.ts.A, "att-6", []llm.Message{partsMsg("user", text("summarize"), doc)}, "ok"))

	require.Empty(t, store.calls())

	atts := e.attachments()
	require.Len(t, atts, 1)
	require.Equal(t, "failed", atts[0].Status)
	require.Equal(t, "file", atts[0].Kind)
	require.Equal(t, "report.pdf", *atts[0].OriginalName)
	require.NotEmpty(t, *atts[0].Error)
	require.EqualValues(t, 1, e.sum("chat_history_attachment_failures_total", ""))

	_, parts := e.storedParts(atts[0].MessageID)
	require.Equal(t, map[string]any{"type": "file", "attachment_id": atts[0].ID.String()}, parts[1])
}

// serveBytes returns an httptest server on 127.0.0.1 serving body with status code.
func serveBytes(t *testing.T, status int, contentType string, body []byte) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}

		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	return srv
}

// conflictStage runs the real InTx, then inject (which simulates another instance writing first).
type conflictStage struct {
	inTxOnly

	inject func(ctx context.Context, tx *ent.Tx, ev *Event, inserted []*MessageRow)
}

func (s *conflictStage) InTx(ctx context.Context, tx *ent.Tx, ev *Event, inserted []*MessageRow) error {
	if err := s.attachments.InTx(ctx, tx, ev, inserted); err != nil {
		return err
	}

	s.inject(ctx, tx, ev, inserted)

	return nil
}

func TestAttachmentsAnswerConflictDropsOwnRows(t *testing.T) {
	e := newWriterEnv(t)
	store := &recordingStore{}

	var theirs uuid.UUID

	stage := &conflictStage{inTxOnly: inTxOnly{attachments: newAttachments(e.client, store, loopbackFetcher(1<<20), attConfig(), e.m)}}
	stage.inject = func(ctx context.Context, tx *ent.Tx, ev *Event, inserted []*MessageRow) {
		var ans *MessageRow
		for _, r := range inserted {
			if r.ID == ev.OutputMessageID {
				ans = r
			}
		}

		require.NotNil(t, ans)

		tx.ChatMessage.Create().SetID(ans.ID).SetConversationID(ans.ConversationID).SetProjectID(ev.ProjectID).
			SetSequence(99).SetRole("assistant").SetContent(json.RawMessage(`[]`)).
			SetContentHash(ans.ContentHash).SetPrefixHash(ans.PrefixHash).SaveX(ctx)

		theirs = tx.ChatAttachment.Create().SetID(uuid.Must(uuid.NewV7())).SetProjectID(ev.ProjectID).
			SetMessageID(ans.ID).SetPartIndex(1).SetKind("image").SetDirection("output").SetStatus("stored").
			SaveX(ctx).ID
	}
	e.useStage(stage)

	ev := e.event(e.ts.A, "att-conflict", []llm.Message{userMsg("draw")}, "")
	out := partsMsg("assistant", text("here"), imagePart(dataURL("image/png", testPNG(t, 1, 1))), imagePart("http://127.0.0.1:1/b.png"))
	ev.Output = &out
	ev.OutputMessageID = uuid.Must(uuid.NewV7())
	ev.OutputStatus = OutputCompleted
	e.write(ev)

	require.Empty(t, e.deadLines())
	require.Empty(t, stage.pending, "the dropped pending row must not reach AfterCommit")

	atts := e.attachments()
	require.Len(t, atts, 1)
	require.Equal(t, theirs, atts[0].ID)
	require.Zero(t, e.client.ChatAttachment.Query().Where(chatattachment.MessageID(ev.OutputMessageID)).
		CountX(schematype.SkipSoftDelete(e.ctx))-1, "dropped rows are deleted, not soft-deleted")
}

func TestAttachmentsExactReplay(t *testing.T) {
	e := newWriterEnv(t)
	img := testPNG(t, 2, 2)
	srv := serveBytes(t, http.StatusOK, "image/png", img)
	store := &recordingStore{}
	e.useStage(newAttachments(e.client, store, loopbackFetcher(1<<20), attConfig(), e.m))

	ev := e.event(e.ts.A, "att-replay", []llm.Message{
		partsMsg("user", text("compare"), imagePart(dataURL("image/png", img)), imagePart(srv.URL+"/b.png")),
	}, "")
	out := partsMsg("assistant", text("drawn"), imagePart(dataURL("image/png", img)))
	ev.Output = &out
	ev.OutputMessageID = uuid.Must(uuid.NewV7())
	ev.OutputStatus = OutputCompleted

	e.write(ev)
	e.write(ev)

	atts := e.attachments()
	require.Len(t, atts, 3)

	for _, a := range atts {
		require.Equal(t, "stored", a.Status)
	}

	puts := map[string]int{}
	for _, p := range store.calls() {
		puts[p.key]++
	}

	require.Len(t, puts, 3)

	for k, n := range puts {
		require.Equal(t, 1, n, k)
	}
}
