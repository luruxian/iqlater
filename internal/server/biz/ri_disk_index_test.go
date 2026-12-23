// 职责: 验证轮次缓存的重启恢复、项目隔离、版本失效及损坏回退。
// 关联文件:
//   internal/server/biz/ri_disk_index.go

package biz

import (
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRIIndexIsolation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index")
	svc := &RoundInsightService{}
	require.NoError(t, svc.enableIndex(dir))
	k := turnCacheKey{1, 7, 1234}
	v := harnessTurnInfo{query: "fixture-only-private-preview", ordinal: 8, assignments: []delegation{{name: "subtask", id: "x"}}}
	svc.index.save(k, v)
	path := filepath.Join(dir, k.filename())
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(raw), v.query)
	next := &RoundInsightService{}
	require.NoError(t, next.enableIndex(dir))
	got, ok := next.index.load(k)
	require.True(t, ok)
	require.Equal(t, v, got)
	for _, bad := range []turnCacheKey{{2, 7, 1234}, {1, 7, 1235}} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, bad.filename()), raw, 0600))
		_, ok := next.index.load(bad)
		require.False(t, ok)
	}
	require.NoError(t, os.WriteFile(path, []byte("bad"), 0600))
	_, ok = next.index.load(k)
	require.False(t, ok)
	next.index.save(k, v)
	old := time.Now().Add(-9 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(path, old, old))
	next.index.prune()
	require.NoFileExists(t, path)
}
