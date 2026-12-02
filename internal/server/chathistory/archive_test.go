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
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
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
	a := newArchiver(st, t.TempDir(), 1, nil, testNow)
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

func TestArchiveKeysUniqueAcrossRestarts(t *testing.T) {
	t1 := testNow()
	a1 := newArchiver(&memStore{}, t.TempDir(), 1, nil, func() time.Time { return t1 })
	a2 := newArchiver(&memStore{}, t.TempDir(), 1, nil, func() time.Time { return t1.Add(time.Millisecond) })
	require.NotEqual(t, a1.seq.Load(), a2.seq.Load())
	require.Greater(t, a1.nextSeq(), uint64(0))
	require.NotEqual(t, a1.nextSeq(), a1.nextSeq())
}

func TestArchiveFallsBackToLocal(t *testing.T) {
	st := &memStore{fail: true}
	dir := t.TempDir()
	m, err := NewMetrics(nil)
	require.NoError(t, err)

	a := newArchiver(st, dir, 2, m, testNow)
	a.Archive(context.Background(), []*Event{{CompanyID: 7, LLMRequestID: uuid.New()}})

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
