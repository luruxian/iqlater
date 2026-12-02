// 职责: 验证溢出文件的补写顺序、成功后删除、重启续补、损坏行处理、死信格式和并发追加下的顺序。
// 关联文件:
//
//	internal/server/chathistory/spill.go
package chathistory

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func openTestSpill(t *testing.T, dir string, shards int, maxBytes int64) *Spill {
	t.Helper()

	m, err := NewMetrics(nil)
	require.NoError(t, err)

	sp, err := OpenSpill(dir, shards, maxBytes, m)
	require.NoError(t, err)
	t.Cleanup(func() { _ = sp.Close() })

	return sp
}

func spillFiles(t *testing.T, dir string, shard int) []string {
	t.Helper()

	matches, err := filepath.Glob(filepath.Join(dir, "w"+strconv.Itoa(shard), "*.jsonl"))
	require.NoError(t, err)

	return matches
}

func TestSpillReplayDeletesFileOnlyAfterSuccess(t *testing.T) {
	dir := t.TempDir()
	sp := openTestSpill(t, dir, 1, 1<<30)

	evs := []*Event{smallEvent(1, 1), smallEvent(1, 1), smallEvent(1, 1)}
	require.True(t, sp.Append(0, evs))

	boom := errors.New("db down")
	err := sp.Replay(context.Background(), 0, 2, func([]*Event) error { return boom })
	require.ErrorIs(t, err, boom)
	require.Len(t, spillFiles(t, dir, 0), 1)
	require.True(t, sp.Pending(0))
	require.Positive(t, sp.Bytes())

	var batches [][]uuid.UUID

	require.NoError(t, sp.Replay(context.Background(), 0, 2, func(b []*Event) error {
		batches = append(batches, ids(b))
		return nil
	}))
	require.Equal(t, [][]uuid.UUID{ids(evs[:2]), ids(evs[2:])}, batches)
	require.Empty(t, spillFiles(t, dir, 0))
	require.False(t, sp.Pending(0))
	require.Equal(t, int64(0), sp.Bytes())
}

func TestSpillResumesExistingFilesAfterRestart(t *testing.T) {
	dir := t.TempDir()

	m, err := NewMetrics(nil)
	require.NoError(t, err)

	sp1, err := OpenSpill(dir, 2, 1<<30, m)
	require.NoError(t, err)

	first := []*Event{smallEvent(1, 1), smallEvent(1, 1)}
	require.True(t, sp1.Append(1, first[:1]))
	// 失败的 Replay 会封住当前段，后面的追加写进新段，重启后要按段顺序补写。
	require.Error(t, sp1.Replay(context.Background(), 1, 10, func([]*Event) error { return errors.New("keep") }))
	require.True(t, sp1.Append(1, first[1:]))
	require.NoError(t, sp1.Close())
	require.False(t, sp1.Append(1, []*Event{smallEvent(1, 1)}))

	sp2 := openTestSpill(t, dir, 2, 1<<30)
	require.True(t, sp2.Pending(1))
	require.False(t, sp2.Pending(0))
	require.Positive(t, sp2.Bytes())

	later := smallEvent(1, 1)
	require.True(t, sp2.Append(1, []*Event{later}))

	require.Equal(t, ids(append(first, later)), ids(replayAll(t, sp2, 1)))
	require.False(t, sp2.Pending(1))
	require.Equal(t, int64(0), sp2.Bytes())
}

func TestSpillReplaySkipsCorruptLineToDeadLetter(t *testing.T) {
	dir := t.TempDir()

	good1, good2 := smallEvent(1, 1), smallEvent(1, 1)
	b1, err := json.Marshal(good1)
	require.NoError(t, err)
	b2, err := json.Marshal(good2)
	require.NoError(t, err)

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "w0"), 0o755))
	// 中间一行损坏，最后一行没有换行（崩溃时写了一半之前的完整行）。
	content := string(b1) + "\n" + `{"v":1,"llm_request_id":"trunc` + "\n" + string(b2)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "w0", "100.jsonl"), []byte(content), 0o644))

	sp := openTestSpill(t, dir, 1, 1<<30)
	require.True(t, sp.Pending(0))
	require.Equal(t, ids([]*Event{good1, good2}), ids(replayAll(t, sp, 0)))
	require.Empty(t, spillFiles(t, dir, 0))

	lines := readDeadLines(t, dir)
	require.Len(t, lines, 1)
	require.Contains(t, lines[0], "raw")
	require.Contains(t, lines[0], "error")
	require.Contains(t, lines[0], "at")
}

func TestSpillDeadLetterFormat(t *testing.T) {
	dir := t.TempDir()
	sp := openTestSpill(t, dir, 1, 1<<30)

	ev := smallEvent(3, 9)
	ev.CompanyID = 5
	require.NoError(t, sp.DeadLetter(ev, errors.New("cross company write")))

	day := time.Now().UTC().Format("2006-01-02")
	f, err := os.Open(filepath.Join(dir, "dead", day+".jsonl"))
	require.NoError(t, err)

	defer f.Close()

	var rec struct {
		Event *Event    `json:"event"`
		Error string    `json:"error"`
		At    time.Time `json:"at"`
	}

	sc := bufio.NewScanner(f)
	require.True(t, sc.Scan())
	require.NoError(t, json.Unmarshal(sc.Bytes(), &rec))
	require.False(t, sc.Scan())

	require.Equal(t, ev.LLMRequestID, rec.Event.LLMRequestID)
	require.Equal(t, 5, rec.Event.CompanyID)
	require.Equal(t, "cross company write", rec.Error)
	require.WithinDuration(t, time.Now(), rec.At, time.Minute)
}

func TestSpillAppendRejectsWhenBufferFull(t *testing.T) {
	sp := openTestSpill(t, t.TempDir(), 1, 1<<30)

	resume := pauseWriterT(t, sp, 0)

	evs := make([]*Event, spillBufferEvents)
	for i := range evs {
		evs[i] = smallEvent(1, 1)
	}

	require.True(t, sp.Append(0, evs))
	require.False(t, sp.Append(0, []*Event{smallEvent(1, 1)}))

	resume()
	require.Len(t, replayAll(t, sp, 0), spillBufferEvents)
}

func TestSpillReplayOrderWithConcurrentAppend(t *testing.T) {
	sp := openTestSpill(t, t.TempDir(), 1, 1<<30)

	const total = 3000

	all := make([]*Event, total)
	for i := range all {
		all[i] = smallEvent(1, 1)
	}

	var (
		wg  sync.WaitGroup
		got []*Event
	)

	wg.Add(1)

	go func() {
		defer wg.Done()

		for i := 0; i < total; {
			if sp.Append(0, all[i:i+1]) {
				i++
			} else {
				time.Sleep(time.Millisecond)
			}
		}
	}()

	deadline := time.Now().Add(10 * time.Second)
	for len(got) < total && time.Now().Before(deadline) {
		require.NoError(t, sp.Replay(context.Background(), 0, 50, func(b []*Event) error {
			got = append(got, b...)
			return nil
		}))
	}

	wg.Wait()

	got = append(got, replayAll(t, sp, 0)...)
	require.Equal(t, ids(all), ids(got))
}

func readDeadLines(t *testing.T, dir string) []string {
	t.Helper()

	matches, err := filepath.Glob(filepath.Join(dir, "dead", "*.jsonl"))
	require.NoError(t, err)

	var lines []string

	for _, p := range matches {
		f, err := os.Open(p)
		require.NoError(t, err)

		sc := bufio.NewScanner(f)
		for sc.Scan() {
			lines = append(lines, sc.Text())
		}

		f.Close()
	}

	return lines
}

func TestSpillReassignsOrphanShardDirsWhenWorkersShrink(t *testing.T) {
	dir := t.TempDir()

	m, err := NewMetrics(nil)
	require.NoError(t, err)

	sp3, err := OpenSpill(dir, 3, 1<<30, m)
	require.NoError(t, err)

	var all []*Event

	for shard := 0; shard < 3; shard++ {
		for i := 0; i < 2; i++ {
			// 每个分片写两段，确认孤儿目录里多个文件按顺序补写。
			ev := smallEvent(shard, i)
			require.True(t, sp3.Append(shard, []*Event{ev}))
			require.Error(t, sp3.Replay(context.Background(), shard, 10, func([]*Event) error { return errors.New("keep") }))

			all = append(all, ev)
		}
	}

	require.NoError(t, sp3.Close())

	sp2 := openTestSpill(t, dir, 2, 1<<30)
	require.True(t, sp2.Pending(0))
	require.True(t, sp2.Pending(1))

	// w2 分给分片 0：孤儿文件先于分片 0 自己的文件和新追加的事件。
	later := smallEvent(9, 9)
	require.True(t, sp2.Append(0, []*Event{later}))

	got0 := replayAll(t, sp2, 0)
	require.Equal(t, ids([]*Event{all[4], all[5], all[0], all[1], later}), ids(got0))

	got1 := replayAll(t, sp2, 1)
	require.Equal(t, ids(all[2:4]), ids(got1))

	require.NoDirExists(t, filepath.Join(dir, "w2"))
	require.DirExists(t, filepath.Join(dir, "w0"))
	require.False(t, sp2.Pending(0))
	require.False(t, sp2.Pending(1))
	require.Equal(t, int64(0), sp2.Bytes())
}

func TestSpillRemovesEmptyOrphanDirOnOpen(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "w5"), 0o755))

	sp := openTestSpill(t, dir, 2, 1<<30)
	require.NoDirExists(t, filepath.Join(dir, "w5"))
	require.False(t, sp.Pending(1))
}

func flushShard(t *testing.T, sp *Spill, shard int) {
	t.Helper()
	require.NoError(t, sp.flush(context.Background(), sp.shards[shard]))
}

func TestSpillWriteErrorSealsSegmentAndDropsUnwritten(t *testing.T) {
	dir := t.TempDir()
	sp := openTestSpill(t, dir, 1, 1<<30)

	e1, e2, e3 := smallEvent(1, 1), smallEvent(1, 1), smallEvent(1, 1)
	require.True(t, sp.Append(0, []*Event{e1}))
	flushShard(t, sp, 0)

	// 模拟磁盘写失败：当前段的文件句柄已经不可写。
	sh := sp.shards[0]
	sh.mu.Lock()
	require.NoError(t, sh.cur.Close())
	sh.mu.Unlock()

	require.True(t, sp.Append(0, []*Event{e2}))
	flushShard(t, sp, 0)
	require.Equal(t, int64(1), sp.dropped.Load())

	sh.mu.Lock()
	require.Nil(t, sh.cur, "segment must be sealed after a write error")
	sh.mu.Unlock()

	require.True(t, sp.Append(0, []*Event{e3}))
	flushShard(t, sp, 0)
	require.Len(t, spillFiles(t, dir, 0), 2)

	require.Equal(t, ids([]*Event{e1, e3}), ids(replayAll(t, sp, 0)))
	require.Equal(t, int64(1), sp.dropped.Load())
}

func TestSpillWriterPanicDropsUnwrittenEvents(t *testing.T) {
	sp := openTestSpill(t, t.TempDir(), 1, 1<<30)

	sp.beforeWrite = func() { panic("boom") }

	require.True(t, sp.Append(0, []*Event{smallEvent(1, 1), smallEvent(1, 1)}))
	flushShard(t, sp, 0)
	require.Equal(t, int64(2), sp.dropped.Load())
	require.False(t, sp.Pending(0))

	// 写入器在 panic 后继续工作。
	sp.beforeWrite = nil
	ev := smallEvent(1, 1)
	require.True(t, sp.Append(0, []*Event{ev}))
	require.Equal(t, []uuid.UUID{ev.LLMRequestID}, ids(replayAll(t, sp, 0)))
}

func TestSpillPrependSortsBeforeExistingSegments(t *testing.T) {
	dir := t.TempDir()
	sp := openTestSpill(t, dir, 1, 1<<30)

	s1, s2 := smallEvent(1, 1), smallEvent(1, 1)
	require.True(t, sp.Append(0, []*Event{s1}))
	require.Error(t, sp.Replay(context.Background(), 0, 10, func([]*Event) error { return errors.New("keep") }))
	require.True(t, sp.Append(0, []*Event{s2}))

	h1, h2 := smallEvent(1, 1), smallEvent(1, 1)
	require.True(t, sp.Prepend(0, []*Event{h1, h2}))
	flushShard(t, sp, 0)

	require.NoError(t, sp.Close())

	sp2 := openTestSpill(t, dir, 1, 1<<30)
	require.Equal(t, ids([]*Event{h1, h2, s1, s2}), ids(replayAll(t, sp2, 0)))
}

func TestSpillPrependDoesNotCountAgainstAppendCap(t *testing.T) {
	sp := openTestSpill(t, t.TempDir(), 1, 1<<30)

	resume := pauseWriterT(t, sp, 0)

	head := make([]*Event, spillBufferEvents+500)
	for i := range head {
		head[i] = smallEvent(1, 1)
	}

	require.True(t, sp.Prepend(0, head))

	// 非队头事件仍然按 1000 个上限计算。
	tail := make([]*Event, spillBufferEvents)
	for i := range tail {
		tail[i] = smallEvent(1, 1)
	}

	require.True(t, sp.Append(0, tail[:1]))
	require.True(t, sp.Append(0, tail[1:]))
	require.False(t, sp.Append(0, []*Event{smallEvent(1, 1)}))

	resume()
	require.Equal(t, ids(append(head, tail...)), ids(replayAll(t, sp, 0)))
}

// pauseWriterT 暂停写入器，并在测试结束时（早于关闭 Spill）恢复，断言失败时不会卡死在 Close。
func pauseWriterT(t *testing.T, sp *Spill, shard int) func() {
	t.Helper()

	sp.pauseWriter(shard)

	var once sync.Once

	resume := func() { once.Do(func() { sp.resumeWriter(shard) }) }
	t.Cleanup(resume)

	return resume
}
