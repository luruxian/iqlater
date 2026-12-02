// 职责: 测试归档的按公司拆分、key 格式和本地回退重传。
// 关联文件:
//
//	internal/server/chathistory/archive.go
package chathistory

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

type memStore struct {
	mu   sync.Mutex
	objs map[string][]byte
	ct   map[string]string
	fail bool
}

func (m *memStore) Put(_ context.Context, key string, body []byte, ct string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.fail {
		return errors.New("boom")
	}

	if m.objs == nil {
		m.objs, m.ct = map[string][]byte{}, map[string]string{}
	}

	m.objs[key] = body
	m.ct[key] = ct

	return nil
}

func gunzipLines(t *testing.T, b []byte) []string {
	t.Helper()

	zr, err := gzip.NewReader(bytes.NewReader(b))
	require.NoError(t, err)

	var lines []string

	sc := bufio.NewScanner(zr)
	sc.Buffer(nil, 1<<20)

	for sc.Scan() {
		lines = append(lines, sc.Text())
	}

	require.NoError(t, sc.Err())

	return lines
}

func testNow() time.Time { return time.Date(2026, 12, 2, 3, 4, 5, 0, time.UTC) }

func TestArchiveSplitsByCompany(t *testing.T) {
	st := &memStore{}
	a := mustArchiver(t, st, t.TempDir(), 1, nil, testNow)
	a.Archive(context.Background(), []*Event{
		{CompanyID: 1, LLMRequestID: uuid.New()},
		{CompanyID: 2, LLMRequestID: uuid.New()},
		{CompanyID: 1, LLMRequestID: uuid.New()},
	})
	require.Len(t, st.objs, 2)

	var keys []string
	for k := range st.objs {
		keys = append(keys, k)
		require.Equal(t, "application/gzip", st.ct[k])
	}

	sort.Strings(keys)
	require.Contains(t, keys[0], "archive/company=1/dt=2026-12-02/hour=03/")
	require.Contains(t, keys[1], "archive/company=2/dt=2026-12-02/hour=03/")
	require.Len(t, gunzipLines(t, st.objs[keys[0]]), 2)
	require.Len(t, gunzipLines(t, st.objs[keys[1]]), 1)
}

func TestArchiveKeyFormat(t *testing.T) {
	got := archiveKey(5, time.Date(2026, 12, 2, 3, 4, 0, 0, time.UTC), 1, 9)
	require.Equal(t, "archive/company=5/dt=2026-12-02/hour=03/1-9.jsonl.gz", got)
}

func mustArchiver(t *testing.T, st ObjectStore, dir string, worker int, m *Metrics, now func() time.Time) *archiver {
	t.Helper()

	a, err := newArchiver(st, dir, worker, m, now)
	require.NoError(t, err)

	return a
}

func TestNewArchiverValidates(t *testing.T) {
	_, err := newArchiver(&memStore{}, "", 1, nil, nil)
	require.Error(t, err)
	_, err = newArchiver(nil, t.TempDir(), 1, nil, nil)
	require.Error(t, err)
}

func TestArchiveKeysUniqueAcrossRestarts(t *testing.T) {
	st := &memStore{}
	ev := []*Event{{CompanyID: 1, LLMRequestID: uuid.New()}}

	clock := testNow()
	a1 := mustArchiver(t, st, t.TempDir(), 1, nil, func() time.Time { return clock })
	a1.Archive(context.Background(), ev)
	a1.Archive(context.Background(), ev)

	clock = clock.Add(time.Millisecond) // 同一小时内重启
	a2 := mustArchiver(t, st, t.TempDir(), 1, nil, func() time.Time { return clock })
	a2.Archive(context.Background(), ev)
	a2.Archive(context.Background(), ev)

	require.Len(t, st.objs, 4)
}

func TestArchiveSkipsUnencodableEvent(t *testing.T) {
	st := &memStore{}
	a := mustArchiver(t, st, t.TempDir(), 1, nil, testNow)
	good1 := &Event{CompanyID: 1, LLMRequestID: uuid.New()}
	bad := &Event{CompanyID: 1, LLMRequestID: uuid.New(), Parameters: json.RawMessage("{not json")}
	good2 := &Event{CompanyID: 1, LLMRequestID: uuid.New()}
	a.Archive(context.Background(), []*Event{good1, bad, good2})
	require.Len(t, st.objs, 1)

	for _, b := range st.objs {
		lines := gunzipLines(t, b)
		require.Len(t, lines, 2)
		require.Contains(t, lines[0], good1.LLMRequestID.String())
		require.Contains(t, lines[1], good2.LLMRequestID.String())
	}

	// 全部失败时不上传空文件。
	st2 := &memStore{}
	a2 := mustArchiver(t, st2, t.TempDir(), 1, nil, testNow)
	a2.Archive(context.Background(), []*Event{bad})
	require.Empty(t, st2.objs)
}

func TestArchiveRoundTrip(t *testing.T) {
	st := &memStore{}
	a := mustArchiver(t, st, t.TempDir(), 1, nil, testNow)
	in := &Event{
		CompanyID: 3, LLMRequestID: uuid.New(),
		StartedAt: testNow(), FinishedAt: testNow().Add(time.Second),
		Parameters: json.RawMessage(`{"a":1}`),
	}
	a.Archive(context.Background(), []*Event{in})

	for _, b := range st.objs {
		lines := gunzipLines(t, b)
		require.Len(t, lines, 1)

		var out Event
		require.NoError(t, json.Unmarshal([]byte(lines[0]), &out))
		require.Equal(t, in.CompanyID, out.CompanyID)
		require.Equal(t, in.LLMRequestID, out.LLMRequestID)
		require.True(t, in.StartedAt.Equal(out.StartedAt))
		require.True(t, in.FinishedAt.Equal(out.FinishedAt))
		require.JSONEq(t, string(in.Parameters), string(out.Parameters))
	}
}

func archiveFailureCount(t *testing.T, r *sdkmetric.ManualReader) int64 {
	t.Helper()

	var rm metricdata.ResourceMetrics
	require.NoError(t, r.Collect(context.Background(), &rm))

	for _, sm := range rm.ScopeMetrics {
		for _, mt := range sm.Metrics {
			if mt.Name != "chat_history_archive_failures_total" {
				continue
			}

			var n int64
			for _, dp := range mt.Data.(metricdata.Sum[int64]).DataPoints {
				n += dp.Value
			}

			return n
		}
	}

	return 0
}

func TestArchiveRetryLocalOnlyTouchesArchiveFiles(t *testing.T) {
	st := &memStore{}
	dir := t.TempDir()
	a := mustArchiver(t, st, dir, 1, nil, testNow)

	strays := []string{"w0/123.jsonl", "dead/x.jsonl", "archive/foo.tmp", "archive/company=1/notes.txt"}
	for _, s := range strays {
		p := filepath.Join(dir, filepath.FromSlash(s))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
	}

	key := archiveKey(1, testNow(), 1, 1)
	require.NoError(t, a.writeLocal(key, []byte("gz")))

	n, err := a.RetryLocal(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, map[string][]byte{key: []byte("gz")}, st.objs)

	for _, s := range strays {
		require.FileExists(t, filepath.Join(dir, filepath.FromSlash(s)))
	}

	// 没有 archive 目录时不报错。
	n, err = mustArchiver(t, st, t.TempDir(), 1, nil, testNow).RetryLocal(context.Background())
	require.NoError(t, err)
	require.Equal(t, 0, n)
}

func TestArchiveFallsBackToLocal(t *testing.T) {
	st := &memStore{fail: true}
	dir := t.TempDir()
	reader := sdkmetric.NewManualReader()
	m, err := NewMetrics(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	require.NoError(t, err)

	a := mustArchiver(t, st, dir, 2, m, testNow)
	a.Archive(context.Background(), []*Event{{CompanyID: 7, LLMRequestID: uuid.New()}})

	require.EqualValues(t, 1, archiveFailureCount(t, reader))

	var files []string
	require.NoError(t, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			files = append(files, filepath.ToSlash(rel))
		}

		return err
	}))
	require.Len(t, files, 1)
	require.Contains(t, files[0], "archive/company=7/dt=2026-12-02/hour=03/2-")

	// 仍然失败：文件保留。
	n, err := a.RetryLocal(context.Background())
	require.Error(t, err)
	require.Equal(t, 0, n)
	require.FileExists(t, filepath.Join(dir, files[0]))

	st.fail = false
	n, err = a.RetryLocal(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.NoFileExists(t, filepath.Join(dir, files[0]))
	require.Len(t, gunzipLines(t, st.objs[files[0]]), 1)
}
