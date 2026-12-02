// 职责: 按分片把溢出事件追加到本地分段 JSONL 文件，按顺序补写，并写死信文件。
// 关联文件:
//
//	internal/server/chathistory/queue.go
//	internal/server/chathistory/event.go
//	internal/server/chathistory/metrics.go
//
// 注意事项:
//
//	Append 在请求路径上调用，不能做磁盘 IO 或等待：只把事件放进分片写入器的缓冲区，由写入器 goroutine 落盘。
//	Pending 从事件被缓冲区接收起为真，直到它被补写且所在文件删除；写入器先登记文件再扣减缓冲计数，中间没有空档。
//	Replay 先让写入器把缓冲区刷到磁盘并封住当前段，再按段顺序读；新追加的事件只会进新段，排在已有数据之后。
//	溢出文件名是 {unix_nano}.jsonl，同一分片内单调递增；重启时扫描已有文件续补。
//	Prepend 的段取本分片第一个已有段的 nano-1 作文件名，重启后仍排在最前（旧 worker 目录除外）。
//	写盘出错时封住当前段，只把没有完整写入的事件计入丢弃；半行在补写时按损坏行进死信。
//	worker 数量减少后，w{k}（k >= 分片数）目录分给分片 k % 分片数，先于该分片自己的文件补写，补完后删除目录。
//	减少 worker 会改变用户到分片的映射，重分片前后同一用户的溢出事件不保证跨分片顺序。
package chathistory

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/looplj/axonhub/internal/log"
)

const (
	// spillBufferEvents 是每个分片写入器缓冲区可容纳的事件数。
	spillBufferEvents = 1000
	// spillSegmentBytes 是单个溢出文件的最大字节数，超过后开新段。
	spillSegmentBytes = 64 << 20
	// spillChanCap 给缓冲区里的批次留足槽位，再加上 Replay 的刷盘标记，保证发送永不阻塞。
	spillChanCap = spillBufferEvents + 8
)

type spillItem struct {
	evs      []*Event
	reserved int64
	// head 为真时写成排在本分片已有段之前的新段（Prepend）。
	head bool
	// done 非 nil 时是 Replay 的刷盘标记：写入器处理到这里说明之前的事件都已落盘。
	done chan struct{}
}

type spillShard struct {
	n   int
	dir string

	// appendMu 保护 closed 和向 ch 的发送，Close 在它的保护下关闭 ch。
	appendMu sync.Mutex
	closed   bool
	ch       chan spillItem

	// buffered 是已接收但还没落盘的事件数（含 Prepend 的）；Pending 看它。
	buffered atomic.Int64
	// headBuffered 是 buffered 里 Prepend 的部分，不占 Append 的 1000 个事件上限，
	// 否则积压放回队头后，写入器写完之前新事件会全被拒收丢弃。
	headBuffered atomic.Int64

	// replayMu 让同一分片同一时刻只有一个 Replay。
	replayMu sync.Mutex

	// mu 保护下面的文件状态。
	mu        sync.Mutex
	files     []string
	fileSizes map[string]int64
	cur       *os.File
	curPath   string
	curSize   int64
	lastNano  int64
	nfiles    atomic.Int64
	// orphanDirs 是分给本分片的旧 worker 目录（w{k}，k >= 分片数），补完后删除。
	orphanDirs map[string]bool
	writerEnd  chan struct{}

	// pauseMu 只给测试用来暂停写入器。
	pauseMu sync.Mutex
}

// Spill 管理所有分片的溢出文件和死信文件。
type Spill struct {
	dir          string
	maxBytes     int64
	segmentBytes int64
	m            *Metrics
	shards       []*spillShard

	diskBytes     atomic.Int64
	reservedBytes atomic.Int64

	deadMu    sync.Mutex
	closeOnce sync.Once

	// dropped 和 beforeWrite 只给测试用。
	dropped     atomic.Int64
	beforeWrite func()
}

// OpenSpill 创建或打开溢出目录，扫描已有的溢出文件以便重启后续补。
func OpenSpill(dir string, shards int, maxBytes int64, m *Metrics) (*Spill, error) {
	if shards <= 0 {
		return nil, fmt.Errorf("invalid spill shard count %d", shards)
	}

	if m == nil {
		var err error
		if m, err = NewMetrics(nil); err != nil {
			return nil, err
		}
	}

	if err := os.MkdirAll(filepath.Join(dir, "dead"), 0o755); err != nil {
		return nil, fmt.Errorf("failed to create dead letter dir: %w", err)
	}

	s := &Spill{dir: dir, maxBytes: maxBytes, segmentBytes: spillSegmentBytes, m: m}

	orphans, err := orphanShardDirs(dir, shards)
	if err != nil {
		return nil, err
	}

	for n := 0; n < shards; n++ {
		sh := &spillShard{
			n:          n,
			dir:        filepath.Join(dir, "w"+strconv.Itoa(n)),
			ch:         make(chan spillItem, spillChanCap),
			fileSizes:  map[string]int64{},
			orphanDirs: map[string]bool{},
			writerEnd:  make(chan struct{}),
		}
		if err := os.MkdirAll(sh.dir, 0o755); err != nil {
			return nil, fmt.Errorf("failed to create spill dir: %w", err)
		}

		// 旧 worker 留下的目录排在本分片自己的文件之前补写。
		for _, od := range orphans[n] {
			if err := s.scanDir(sh, od, true); err != nil {
				return nil, err
			}
		}

		if err := s.scanDir(sh, sh.dir, false); err != nil {
			return nil, err
		}

		sh.nfiles.Store(int64(len(sh.files)))
		s.shards = append(s.shards, sh)
	}

	m.SetSpillBytesFn(s.Bytes)

	for _, sh := range s.shards {
		go s.runWriter(sh)
	}

	return s, nil
}

type segmentName struct {
	path string
	nano int64
}

// orphanShardDirs 找出 w{k}（k >= shards）目录，按 k 升序分给分片 k % shards。
func orphanShardDirs(dir string, shards int) (map[int][]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to read spill dir: %w", err)
	}

	type orphan struct {
		k    int
		path string
	}

	var list []orphan

	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "w") {
			continue
		}

		k, err := strconv.Atoi(strings.TrimPrefix(e.Name(), "w"))
		if err != nil || k < shards {
			continue
		}

		list = append(list, orphan{k: k, path: filepath.Join(dir, e.Name())})
	}

	slices.SortFunc(list, func(a, b orphan) int { return a.k - b.k })

	out := map[int][]string{}
	for _, o := range list {
		out[o.k%shards] = append(out[o.k%shards], o.path)
	}

	return out, nil
}

// scanDir 把目录里的溢出文件按文件名（unix_nano）顺序登记到分片。orphan 目录在文件补完后删除。
func (s *Spill) scanDir(sh *spillShard, dir string, orphan bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("failed to read spill dir: %w", err)
	}

	var segs []segmentName

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".jsonl") {
			continue
		}

		nano, err := strconv.ParseInt(strings.TrimSuffix(name, ".jsonl"), 10, 64)
		if err != nil {
			log.Warn(context.Background(), "ignored spill file with unexpected name",
				log.Int("shard", sh.n), log.String("file", name))

			continue
		}

		segs = append(segs, segmentName{path: filepath.Join(dir, name), nano: nano})
	}

	slices.SortFunc(segs, func(a, b segmentName) int { return int(sign(a.nano - b.nano)) })

	for _, seg := range segs {
		info, err := os.Stat(seg.path)
		if err != nil {
			return fmt.Errorf("failed to stat spill file: %w", err)
		}

		sh.files = append(sh.files, seg.path)
		sh.fileSizes[seg.path] = info.Size()
		s.diskBytes.Add(info.Size())

		if !orphan {
			sh.lastNano = seg.nano
		}
	}

	if orphan {
		sh.orphanDirs[dir] = true

		if len(segs) > 0 {
			log.Warn(context.Background(), "reassigned spill files left by a removed worker",
				log.Int("shard", sh.n), log.String("dir", filepath.Base(dir)), log.Int("count", len(segs)))
		}

		// 已经没有可补写的文件时直接删除；目录里还有别的东西时 Remove 失败，保留。
		if len(segs) == 0 {
			s.removeOrphanDir(sh, dir)
		}
	}

	return nil
}

// removeOrphanDir 在目录为空时删除它；调用方持有 sh.mu 或处于初始化阶段。
func (s *Spill) removeOrphanDir(sh *spillShard, dir string) {
	if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Warn(context.Background(), "failed to remove empty orphan spill dir",
			log.Int("shard", sh.n), log.String("dir", filepath.Base(dir)), log.Cause(err))

		return
	}

	delete(sh.orphanDirs, dir)
}

func sign(v int64) int64 {
	switch {
	case v < 0:
		return -1
	case v > 0:
		return 1
	default:
		return 0
	}
}

// Bytes 返回磁盘上溢出文件的总字节数。
func (s *Spill) Bytes() int64 { return s.diskBytes.Load() }

func (s *Spill) shard(n int) *spillShard {
	if s == nil || n < 0 || n >= len(s.shards) {
		return nil
	}

	return s.shards[n]
}

// Append 把事件交给分片写入器，不做磁盘 IO。缓冲区满、超过 maxBytes 或已关闭时返回 false。
// 缓冲区为空时允许一次放入超过 1000 个事件的批次，避免大批次永远放不进去。
func (s *Spill) Append(shard int, evs []*Event) bool {
	return s.enqueueItem(shard, evs, false)
}

// Prepend 把事件交给写入器，写成排在本分片所有已有溢出段之前的新段（旧 worker 目录仍然最先补写）。
// 用于把比溢出数据更早的事件（内存队列里的积压、写库失败的批次）放回队头。不做磁盘 IO；
// 不受缓冲区 1000 个事件的限制（这些事件本来就在内存里），只在超过 maxBytes 或已关闭时返回 false。
// 不能和同一分片的 Replay 并发调用，否则正在进行的 Replay 会把新的队头段排到它已经快照的文件之后。
func (s *Spill) Prepend(shard int, evs []*Event) bool {
	return s.enqueueItem(shard, evs, true)
}

func (s *Spill) enqueueItem(shard int, evs []*Event, head bool) bool {
	sh := s.shard(shard)
	if sh == nil {
		return false
	}

	if len(evs) == 0 {
		return true
	}

	var reserve int64
	for _, ev := range evs {
		reserve += ev.ApproxBytes()
	}

	sh.appendMu.Lock()
	defer sh.appendMu.Unlock()

	if sh.closed {
		return false
	}

	if n := sh.buffered.Load() - sh.headBuffered.Load(); !head && n > 0 && n+int64(len(evs)) > spillBufferEvents {
		return false
	}

	if s.diskBytes.Load()+s.reservedBytes.Load()+reserve > s.maxBytes {
		return false
	}

	if head {
		sh.headBuffered.Add(int64(len(evs)))
	}

	sh.buffered.Add(int64(len(evs)))
	s.reservedBytes.Add(reserve)

	select {
	case sh.ch <- spillItem{evs: evs, reserved: reserve, head: head}:
	default:
		sh.buffered.Add(-int64(len(evs)))
		s.reservedBytes.Add(-reserve)

		if head {
			sh.headBuffered.Add(-int64(len(evs)))
		}

		return false
	}

	s.m.Spilled.Add(context.Background(), int64(len(evs)))

	return true
}

// Pending 报告分片是否还有未补写的数据，包括写入器缓冲区里的事件。
func (s *Spill) Pending(shard int) bool {
	sh := s.shard(shard)
	if sh == nil {
		return false
	}

	return sh.buffered.Load() > 0 || sh.nfiles.Load() > 0
}

func (s *Spill) runWriter(sh *spillShard) {
	defer close(sh.writerEnd)
	defer func() {
		if r := recover(); r != nil {
			log.Error(context.Background(), "chat history spill writer panicked",
				log.Int("shard", sh.n), log.Any("panic", r), log.Stack("stack"))
		}
	}()
	defer func() {
		sh.mu.Lock()
		s.closeCurrent(sh)
		sh.mu.Unlock()
	}()

	for item := range sh.ch {
		s.handleItem(sh, item)
	}
}

func (s *Spill) handleItem(sh *spillShard, item spillItem) {
	sh.pauseMu.Lock()
	defer sh.pauseMu.Unlock()

	if item.done != nil {
		close(item.done)
		return
	}

	// settled[i] 为真表示第 i 个事件已经落盘或已经计入丢弃；panic 时其余的计入丢弃。
	settled := make([]bool, len(item.evs))

	// 先登记并写盘，最后才扣减缓冲计数，保证 Pending 没有空档。
	// headBuffered 在 buffered 之后扣减，读到的非队头计数只会偏小，不会误拒。
	defer func() {
		sh.buffered.Add(-int64(len(item.evs)))
		s.reservedBytes.Add(-item.reserved)

		if item.head {
			sh.headBuffered.Add(-int64(len(item.evs)))
		}
	}()

	defer func() {
		if r := recover(); r != nil {
			log.Error(context.Background(), "chat history spill writer panicked",
				log.Int("shard", sh.n), log.Any("panic", r), log.Stack("stack"))

			for i, ev := range item.evs {
				if !settled[i] {
					s.drop(ev, sh.n, "dropped spilled chat history event after writer panic", nil)
				}
			}
		}
	}()

	var buf bytes.Buffer

	// ends[i] 是第 i 个事件那一行在 buf 里的结束偏移；-1 表示没有写进 buf。
	ends := make([]int, len(item.evs))

	for i, ev := range item.evs {
		b, err := json.Marshal(ev)
		if err != nil {
			s.drop(ev, sh.n, "failed to marshal spilled chat history event", err)
			settled[i] = true
			ends[i] = -1

			continue
		}

		buf.Write(b)
		buf.WriteByte('\n')

		ends[i] = buf.Len()
	}

	if buf.Len() == 0 {
		return
	}

	dropRest := func(written int, msg string, err error) {
		for i, ev := range item.evs {
			if settled[i] {
				continue
			}

			if ends[i] > written {
				s.drop(ev, sh.n, msg, err)
			}

			settled[i] = true
		}
	}

	settleAll := func() {
		for i := range settled {
			settled[i] = true
		}
	}

	sh.mu.Lock()
	defer sh.mu.Unlock()

	if s.beforeWrite != nil {
		s.beforeWrite()
	}

	if item.head {
		n, err := s.writeHeadSegment(sh, buf.Bytes())
		if err != nil {
			dropRest(n, "failed to write chat history spill head segment", err)
			return
		}

		settleAll()

		return
	}

	if err := s.ensureSegment(sh); err != nil {
		dropRest(0, "failed to create chat history spill file", err)
		return
	}

	n, err := sh.cur.Write(buf.Bytes())
	sh.curSize += int64(n)
	sh.fileSizes[sh.curPath] += int64(n)
	s.diskBytes.Add(int64(n))

	if err != nil {
		// 半行留在文件末尾，补写时按损坏行处理；封住这一段，下一批不会接在半行后面。
		s.closeCurrent(sh)
		dropRest(n, "failed to write chat history spill file", err)

		return
	}

	settleAll()
}

// writeHeadSegment 写一个文件名排在本分片自己已有段之前的新段，并登记在旧 worker 目录的文件之后；
// 调用方持有 sh.mu。返回实际写入的字节数。
func (s *Spill) writeHeadSegment(sh *spillShard, data []byte) (int, error) {
	pos := len(sh.files)
	firstOwn := int64(0)

	for i, p := range sh.files {
		if filepath.Dir(p) != sh.dir {
			continue
		}

		pos = i
		firstOwn, _ = strconv.ParseInt(strings.TrimSuffix(filepath.Base(p), ".jsonl"), 10, 64)

		break
	}

	var nano int64
	if pos < len(sh.files) {
		nano = firstOwn - 1
	} else {
		nano = max(time.Now().UnixNano(), sh.lastNano+1)
		sh.lastNano = nano
	}

	path := filepath.Join(sh.dir, strconv.FormatInt(nano, 10)+".jsonl")

	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}

	sh.files = slices.Insert(sh.files, pos, path)
	sh.nfiles.Store(int64(len(sh.files)))

	n, werr := f.Write(data)
	sh.fileSizes[path] = int64(n)
	s.diskBytes.Add(int64(n))

	if cerr := f.Close(); werr == nil && cerr != nil {
		werr = cerr
	}

	return n, werr
}

// ensureSegment 在没有当前段或当前段写满时开新段；调用方持有 sh.mu。
func (s *Spill) ensureSegment(sh *spillShard) error {
	if sh.cur != nil && sh.curSize < s.segmentBytes {
		return nil
	}

	s.closeCurrent(sh)

	nano := time.Now().UnixNano()
	if nano <= sh.lastNano {
		nano = sh.lastNano + 1
	}

	path := filepath.Join(sh.dir, strconv.FormatInt(nano, 10)+".jsonl")

	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}

	sh.lastNano = nano
	sh.cur, sh.curPath, sh.curSize = f, path, 0
	sh.files = append(sh.files, path)
	sh.fileSizes[path] = 0
	sh.nfiles.Store(int64(len(sh.files)))

	return nil
}

// closeCurrent 封住当前段；调用方持有 sh.mu。
func (s *Spill) closeCurrent(sh *spillShard) {
	if sh.cur == nil {
		return
	}

	if err := sh.cur.Close(); err != nil {
		log.Error(context.Background(), "failed to close chat history spill file",
			log.Int("shard", sh.n), log.String("file", sh.curPath), log.Cause(err))
	}

	sh.cur, sh.curPath, sh.curSize = nil, "", 0
}

func (s *Spill) drop(ev *Event, shard int, msg string, err error) {
	s.dropped.Add(1)
	s.m.Dropped.Add(context.Background(), 1)
	log.Error(context.Background(), msg,
		log.Int("shard", shard),
		log.String("llm_request_id", ev.LLMRequestID.String()),
		log.Int("company_id", ev.CompanyID),
		log.Int("project_id", ev.ProjectID),
		log.Cause(err))
}

// flush 等写入器把此前接收的事件都写到磁盘。
func (s *Spill) flush(ctx context.Context, sh *spillShard) error {
	done := make(chan struct{})

	sh.appendMu.Lock()
	if sh.closed {
		sh.appendMu.Unlock()
		// Close 已经等写入器退出，缓冲区已落盘。
		<-sh.writerEnd

		return nil
	}

	select {
	case sh.ch <- spillItem{done: done}:
	default:
		sh.appendMu.Unlock()
		return errors.New("chat history spill writer channel is full")
	}
	sh.appendMu.Unlock()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// sealAndList 封住当前段并返回待补写的文件快照。
func (s *Spill) sealAndList(sh *spillShard) []string {
	sh.mu.Lock()
	defer sh.mu.Unlock()

	s.closeCurrent(sh)

	return slices.Clone(sh.files)
}

// Replay 按文件顺序、文件内按行顺序，每 batch 个事件调用一次 fn。fn 返回错误时立即返回，文件保留；
// 一个文件全部成功后删除。会一直补写到分片没有待补写数据为止。
// 损坏的行（崩溃时写了一半）记 error 日志并写进死信，不会卡住补写。
func (s *Spill) Replay(ctx context.Context, shard, batch int, fn func([]*Event) error) error {
	sh := s.shard(shard)
	if sh == nil {
		return fmt.Errorf("invalid spill shard %d", shard)
	}

	if batch <= 0 {
		batch = 1
	}

	sh.replayMu.Lock()
	defer sh.replayMu.Unlock()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		if err := s.flush(ctx, sh); err != nil {
			return err
		}

		files := s.sealAndList(sh)
		if len(files) == 0 {
			if sh.buffered.Load() == 0 {
				return nil
			}

			continue
		}

		for _, path := range files {
			if err := s.replayFile(ctx, sh, path, batch, fn); err != nil {
				return err
			}

			if err := s.removeFile(sh, path); err != nil {
				return err
			}
		}
	}
}

func (s *Spill) replayFile(ctx context.Context, sh *spillShard, path string, batch int, fn func([]*Event) error) error {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}

		return fmt.Errorf("failed to open spill file: %w", err)
	}
	defer f.Close()

	r := bufio.NewReaderSize(f, 1<<20)
	evs := make([]*Event, 0, batch)
	lineNo := 0

	for {
		line, readErr := r.ReadBytes('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return fmt.Errorf("failed to read spill file: %w", readErr)
		}

		line = bytes.TrimRight(line, "\r\n")
		if len(line) > 0 {
			lineNo++

			var ev Event
			if err := json.Unmarshal(line, &ev); err != nil {
				log.Error(ctx, "skipped corrupt chat history spill line",
					log.Int("shard", sh.n), log.String("file", filepath.Base(path)),
					log.Int("line", lineNo), log.Cause(err))

				if dlErr := s.deadLetterRaw(line, err); dlErr != nil {
					return dlErr
				}
			} else {
				evs = append(evs, &ev)
			}
		}

		if len(evs) >= batch || (errors.Is(readErr, io.EOF) && len(evs) > 0) {
			if err := ctx.Err(); err != nil {
				return err
			}

			if err := fn(evs); err != nil {
				return err
			}

			evs = make([]*Event, 0, batch)
		}

		if errors.Is(readErr, io.EOF) {
			return nil
		}
	}
}

func (s *Spill) removeFile(sh *spillShard, path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to remove spill file: %w", err)
	}

	sh.mu.Lock()
	defer sh.mu.Unlock()

	sh.files = slices.DeleteFunc(sh.files, func(p string) bool { return p == path })
	s.diskBytes.Add(-sh.fileSizes[path])
	delete(sh.fileSizes, path)
	sh.nfiles.Store(int64(len(sh.files)))

	if dir := filepath.Dir(path); sh.orphanDirs[dir] && !slices.ContainsFunc(sh.files, func(p string) bool {
		return filepath.Dir(p) == dir
	}) {
		s.removeOrphanDir(sh, dir)
	}

	return nil
}

type deadRecord struct {
	Event *Event    `json:"event,omitempty"`
	Raw   string    `json:"raw,omitempty"`
	Error string    `json:"error"`
	At    time.Time `json:"at"`
}

// DeadLetter 把事件和错误写入 {dir}/dead/{yyyy-mm-dd}.jsonl（UTC 日期）。
func (s *Spill) DeadLetter(ev *Event, cause error) error {
	if ev == nil {
		return nil
	}

	if err := s.writeDead(deadRecord{Event: ev, Error: errString(cause)}); err != nil {
		return err
	}

	log.Error(context.Background(), "chat history event sent to dead letter",
		log.String("llm_request_id", ev.LLMRequestID.String()),
		log.Int("company_id", ev.CompanyID),
		log.Int("project_id", ev.ProjectID),
		log.Cause(cause))

	return nil
}

func (s *Spill) deadLetterRaw(line []byte, cause error) error {
	return s.writeDead(deadRecord{Raw: string(line), Error: errString(cause)})
}

func (s *Spill) writeDead(rec deadRecord) error {
	rec.At = time.Now().UTC()

	b, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("failed to marshal dead letter: %w", err)
	}

	b = append(b, '\n')

	s.deadMu.Lock()
	defer s.deadMu.Unlock()

	path := filepath.Join(s.dir, "dead", rec.At.Format("2006-01-02")+".jsonl")

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("failed to open dead letter file: %w", err)
	}

	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return fmt.Errorf("failed to write dead letter file: %w", err)
	}

	if err := f.Close(); err != nil {
		return fmt.Errorf("failed to close dead letter file: %w", err)
	}

	s.m.DeadLetter.Add(context.Background(), 1)

	return nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}

	return err.Error()
}

// Close 停止接收新事件，把缓冲区写完并关闭文件。之后 Append 返回 false。
func (s *Spill) Close() error {
	s.closeOnce.Do(func() {
		for _, sh := range s.shards {
			sh.appendMu.Lock()
			sh.closed = true
			close(sh.ch)
			sh.appendMu.Unlock()
		}

		for _, sh := range s.shards {
			<-sh.writerEnd
		}
	})

	return nil
}

func (s *Spill) pauseWriter(shard int)  { s.shards[shard].pauseMu.Lock() }
func (s *Spill) resumeWriter(shard int) { s.shards[shard].pauseMu.Unlock() }
