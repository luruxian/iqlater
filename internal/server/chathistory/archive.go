// 职责: 把原始履历事件按公司 gzip 成 JSONL 归档到对象存储，失败时落本地并支持后台重传。
// 关联文件:
//
//	internal/server/chathistory/objectstore.go
//	internal/server/chathistory/event.go
//	internal/server/chathistory/metrics.go
//
// 注意事项:
//
//	seq 以构造时刻的 UnixNano 为起点递增，同一 worker 编号重启后 key 也不会与旧文件冲突。
//	本地回退文件先写 .tmp 再 rename，RetryLocal 忽略 .tmp，避免上传写了一半的文件。
//	日志不得包含事件内容。
package chathistory

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"go.uber.org/zap"

	"github.com/looplj/axonhub/internal/log"
)

const archiveContentType = "application/gzip"

// Archiver 归档一批原始事件，失败不返回错误（内部落本地并计数）。
type Archiver interface {
	Archive(ctx context.Context, evs []*Event)
}

type noopArchiver struct{}

func (noopArchiver) Archive(context.Context, []*Event) {}

type archiver struct {
	store    ObjectStore
	localDir string
	worker   int
	m        *Metrics
	now      func() time.Time
	seq      atomic.Uint64
}

func newArchiver(store ObjectStore, localDir string, worker int, m *Metrics, now func() time.Time) *archiver {
	if now == nil {
		now = time.Now
	}

	a := &archiver{store: store, localDir: localDir, worker: worker, m: m, now: now}
	a.seq.Store(uint64(now().UnixNano()))

	return a
}

func (a *archiver) nextSeq() uint64 { return a.seq.Add(1) }

func archiveKey(companyID int, t time.Time, worker int, seq uint64) string {
	t = t.UTC()

	return fmt.Sprintf("archive/company=%d/dt=%s/hour=%02d/%d-%d.jsonl.gz",
		companyID, t.Format("2006-01-02"), t.Hour(), worker, seq)
}

// Archive 按公司拆分并上传；上传失败写本地回退文件。
func (a *archiver) Archive(ctx context.Context, evs []*Event) {
	var order []int

	groups := map[int][]*Event{}

	for _, ev := range evs {
		if ev == nil {
			continue
		}

		if _, ok := groups[ev.CompanyID]; !ok {
			order = append(order, ev.CompanyID)
		}

		groups[ev.CompanyID] = append(groups[ev.CompanyID], ev)
	}

	for _, cid := range order {
		a.archiveCompany(ctx, cid, groups[cid])
	}
}

func (a *archiver) archiveCompany(ctx context.Context, companyID int, evs []*Event) {
	body, err := encodeJSONLGzip(evs)
	if err != nil {
		a.countFailure(ctx)
		log.Error(ctx, "failed to encode chat history archive",
			zap.Int("company_id", companyID), zap.Int("events", len(evs)), zap.Error(err))

		return
	}

	key := archiveKey(companyID, a.now(), a.worker, a.nextSeq())

	putErr := a.store.Put(ctx, key, body, archiveContentType)
	if putErr == nil {
		return
	}

	a.countFailure(ctx)

	if err := a.writeLocal(key, body); err != nil {
		log.Error(ctx, "failed to upload chat history archive and failed to save it locally",
			zap.String("key", key), zap.Int("company_id", companyID), zap.NamedError("upload_error", putErr), zap.Error(err))

		return
	}

	log.Warn(ctx, "chat history archive upload failed, saved locally for retry",
		zap.String("key", key), zap.Int("company_id", companyID), zap.Error(putErr))
}

func (a *archiver) countFailure(ctx context.Context) {
	if a.m != nil && a.m.ArchiveFailures != nil {
		a.m.ArchiveFailures.Add(ctx, 1)
	}
}

func encodeJSONLGzip(evs []*Event) ([]byte, error) {
	var buf bytes.Buffer

	zw := gzip.NewWriter(&buf)
	enc := json.NewEncoder(zw) // Encode 每次追加一个换行，即一行一个事件。

	for _, ev := range evs {
		if err := enc.Encode(ev); err != nil {
			return nil, err
		}
	}

	if err := zw.Close(); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

func (a *archiver) writeLocal(key string, body []byte) error {
	path := filepath.Join(a.localDir, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return err
	}

	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}

	return nil
}

// RetryLocal 重传本地回退文件，成功即删除；返回成功上传的文件数。
// 遇到上传失败时继续尝试其余文件，最后返回首个错误，失败的文件保留。
func (a *archiver) RetryLocal(ctx context.Context) (int, error) {
	var (
		uploaded int
		firstErr error
	)

	walkErr := filepath.WalkDir(a.localDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}

			return err
		}

		if ctx.Err() != nil {
			return ctx.Err()
		}

		if d.IsDir() || strings.HasSuffix(path, ".tmp") {
			return nil
		}

		rel, err := filepath.Rel(a.localDir, path)
		if err != nil {
			return err
		}

		key := filepath.ToSlash(rel)

		body, err := os.ReadFile(path)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}

			return nil
		}

		if err := a.store.Put(ctx, key, body, archiveContentType); err != nil {
			if firstErr == nil {
				firstErr = err
			}

			return nil
		}

		if err := os.Remove(path); err != nil {
			log.Warn(ctx, "failed to remove uploaded chat history archive file",
				zap.String("key", key), zap.Error(err))
		}

		uploaded++

		return nil
	})
	if walkErr != nil && firstErr == nil {
		firstErr = walkErr
	}

	return uploaded, firstErr
}
