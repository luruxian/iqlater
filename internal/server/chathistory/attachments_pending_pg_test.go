// 职责: 在 PostgreSQL 上验证 URL 附件的提交后下载上传、失败计数，以及 pending 附件的补偿扫描。
// 关联文件:
//   internal/server/chathistory/attachments_pending.go
//   internal/server/chathistory/attachments_pg_test.go
//   internal/server/chathistory/fetch.go

package chathistory

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/llm"
)

func attemptsOf(t *testing.T, raw json.RawMessage) int {
	t.Helper()

	if len(raw) == 0 {
		return 0
	}

	var md struct {
		Attempts int `json:"attempts"`
	}
	require.NoError(t, json.Unmarshal(raw, &md))

	return md.Attempts
}

func TestAfterCommitStoresPending(t *testing.T) {
	e := newWriterEnv(t)
	img := testPNG(t, 6, 4)
	srv := serveBytes(t, http.StatusOK, "image/png", img)

	store := &recordingStore{}
	e.useStage(newAttachments(e.client, store, loopbackFetcher(1<<20), attConfig(), e.m))

	ev := e.event(e.ts.A, "pend-1", []llm.Message{partsMsg("user", text("see"), imagePart(srv.URL+"/cat.png?sig=secret"))}, "ok")
	e.write(ev)

	atts := e.attachments()
	require.Len(t, atts, 1)

	a := atts[0]
	require.Equal(t, "stored", a.Status)
	require.Equal(t, "image/png", *a.MimeType)
	require.EqualValues(t, len(img), *a.SizeBytes)
	require.Equal(t, sha(img), *a.Sha256)
	require.EqualValues(t, 6, *a.Width)
	require.EqualValues(t, 4, *a.Height)
	require.Equal(t, testBucket, *a.Bucket)
	require.Equal(t, srv.URL+"/cat.png?sig=secret", *a.SourceURL)
	require.Nil(t, a.Error)

	msg := e.client.ChatMessage.GetX(e.ctx, a.MessageID)
	wantKey := ObjectKey(ev.CompanyID, ev.ProjectID, ev.UserID, msg.CreatedAt, msg.ConversationID, msg.ID, 1, "image/png")
	require.Equal(t, wantKey, *a.ObjectKey)

	puts := store.calls()
	require.Len(t, puts, 1)
	require.Equal(t, wantKey, puts[0].key)
	require.Equal(t, img, puts[0].body)
}

func TestAfterCommitFailureCountsAttempt(t *testing.T) {
	e := newWriterEnv(t)
	srv := serveBytes(t, http.StatusInternalServerError, "", nil)
	e.useStage(newAttachments(e.client, &recordingStore{}, loopbackFetcher(1<<20), attConfig(), e.m))

	e.write(e.event(e.ts.A, "pend-2", []llm.Message{partsMsg("user", imagePart(srv.URL+"/x.png"))}, "ok"))

	a := e.attachments()[0]
	require.Equal(t, "pending", a.Status)
	require.Equal(t, 1, attemptsOf(t, a.Metadata))
	require.Contains(t, *a.Error, "500")
	require.EqualValues(t, 0, e.sum("chat_history_attachment_failures_total", ""))
}

func TestAfterCommitTooLargeSkippedAndBlockedFailed(t *testing.T) {
	e := newWriterEnv(t)
	big := serveBytes(t, http.StatusOK, "image/png", make([]byte, 64))
	e.useStage(newAttachments(e.client, &recordingStore{}, loopbackFetcher(10), attConfig(), e.m))

	// 10.0.0.1 is never allowed by loopbackFetcher.
	e.write(e.event(e.ts.A, "pend-3", []llm.Message{
		partsMsg("user", imagePart(big.URL+"/big.png"), imagePart("http://10.0.0.1/internal.png")),
	}, "ok"))

	atts := e.attachments()
	require.Len(t, atts, 2)
	require.Equal(t, "skipped", atts[0].Status)
	require.NotEmpty(t, *atts[0].Error)
	require.Equal(t, "failed", atts[1].Status)
	require.Contains(t, *atts[1].Error, "blocked")
	require.EqualValues(t, 2, e.sum("chat_history_attachment_failures_total", ""))
}

func TestSweepPendingRetriesThenFails(t *testing.T) {
	e := newWriterEnv(t)
	srv := serveBytes(t, http.StatusBadGateway, "", nil)

	att := newAttachments(e.client, &recordingStore{}, loopbackFetcher(1<<20), attConfig(), e.m)
	stage := &inTxOnly{attachments: att} // the process "crashes" before AfterCommit
	e.useStage(stage)

	e.write(e.event(e.ts.A, "sweep-1", []llm.Message{partsMsg("user", imagePart(srv.URL+"/x.png"))}, "ok"))
	require.Len(t, stage.pending, 1)

	ctx := t.Context()

	n, err := att.SweepPending(ctx, time.Hour)
	require.NoError(t, err)
	require.Zero(t, n, "rows younger than olderThan are left alone")

	for i := 1; i <= 2; i++ {
		n, err = att.SweepPending(ctx, 0)
		require.NoError(t, err)
		require.Equal(t, 1, n)

		a := e.attachments()[0]
		require.Equal(t, "pending", a.Status)
		require.Equal(t, i, attemptsOf(t, a.Metadata))
	}

	n, err = att.SweepPending(ctx, 0)
	require.NoError(t, err)
	require.Equal(t, 1, n)

	a := e.attachments()[0]
	require.Equal(t, "failed", a.Status)
	require.Equal(t, 3, attemptsOf(t, a.Metadata))
	require.Contains(t, *a.Error, "502")
	require.EqualValues(t, 1, e.sum("chat_history_attachment_failures_total", ""))

	n, err = att.SweepPending(ctx, 0)
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestSweepPendingStoresAcrossCompanies(t *testing.T) {
	e := newWriterEnv(t)
	img := testPNG(t, 2, 2)
	srv := serveBytes(t, http.StatusOK, "image/png", img)

	store := &recordingStore{}
	att := newAttachments(e.client, store, loopbackFetcher(1<<20), attConfig(), e.m)
	e.useStage(&inTxOnly{attachments: att})

	evA := e.event(e.ts.A, "sweep-2", []llm.Message{partsMsg("user", imagePart(srv.URL+"/a.png"))}, "ok")
	evB := e.event(e.ts.B, "sweep-2", []llm.Message{partsMsg("user", imagePart(srv.URL+"/b.png"))}, "ok")
	e.write(evA, evB)

	n, err := att.SweepPending(t.Context(), 0)
	require.NoError(t, err)
	require.Equal(t, 2, n)

	puts := store.calls()
	require.Len(t, puts, 2)

	keys := map[string]bool{}
	for _, p := range puts {
		keys[p.key] = true
	}

	for _, tn := range []tenant{e.ts.A, e.ts.B} {
		a := e.client.ChatAttachment.Query().OnlyX(systemCtx(e.client, tn.Company))
		require.Equal(t, "stored", a.Status)
		require.True(t, keys[*a.ObjectKey])
		require.True(t, strings.HasPrefix(*a.ObjectKey, "attachments/"+strconv.Itoa(tn.Company.ID)+"/"))
	}
}

func TestSweepPendingSkipsRowWithDBError(t *testing.T) {
	e := newWriterEnv(t)
	img := testPNG(t, 2, 2)
	srv := serveBytes(t, http.StatusOK, "image/png", img)

	store := &recordingStore{}
	att := newAttachments(e.client, store, loopbackFetcher(1<<20), attConfig(), e.m)
	stage := &inTxOnly{attachments: att}
	e.useStage(stage)

	e.write(e.event(e.ts.A, "sweep-err", []llm.Message{
		partsMsg("user", imagePart(srv.URL+"/a.png"), imagePart(srv.URL+"/b.png")),
	}, "ok"))
	require.Len(t, stage.pending, 2)

	bad := e.attachments()[0].ID
	ctx := t.Context()

	_, err := e.client.ExecContext(ctx, `CREATE FUNCTION chat_att_fail() RETURNS trigger AS $$
BEGIN RAISE EXCEPTION 'injected failure'; END $$ LANGUAGE plpgsql`)
	require.NoError(t, err)
	_, err = e.client.ExecContext(ctx, `CREATE TRIGGER chat_att_fail BEFORE UPDATE ON chat_attachments
FOR EACH ROW WHEN (OLD.id = '`+bad.String()+`') EXECUTE FUNCTION chat_att_fail()`)
	require.NoError(t, err)

	n, err := att.SweepPending(ctx, 0)
	require.NoError(t, err)
	require.Equal(t, 1, n)

	atts := e.attachments()
	require.Equal(t, "pending", atts[0].Status)
	require.Equal(t, "stored", atts[1].Status)
}

func TestPendingFailureIncrementIsCompareAndSet(t *testing.T) {
	e := newWriterEnv(t)
	att := newAttachments(e.client, &recordingStore{}, loopbackFetcher(1<<20), attConfig(), e.m)
	e.useStage(&inTxOnly{attachments: att})

	e.write(e.event(e.ts.A, "cas", []llm.Message{partsMsg("user", imagePart("http://127.0.0.1:1/a.png"))}, "ok"))

	stale := e.attachments()[0]
	f := pendingFailure{status: attachmentPending, reason: "boom"}

	// Two tries that read the same row: only the first one counts.
	require.NoError(t, att.finish(e.ctx, stale, f))
	require.NoError(t, att.finish(e.ctx, stale, f))
	require.Equal(t, 1, attemptsOf(t, e.attachments()[0].Metadata))

	fresh := e.attachments()[0]
	require.NoError(t, att.finish(e.ctx, fresh, f))
	require.Equal(t, 2, attemptsOf(t, e.attachments()[0].Metadata))
}
