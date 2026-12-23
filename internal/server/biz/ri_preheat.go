// 职责: 在后台单线程预热最近七天的 Harness 用户轮次索引，增量跟进已结束的请求。
// 关联文件:
//   internal/server/biz/fx_module.go
//   internal/server/biz/round_insight.go
//   internal/authz/host.go
// 注意事项: 不持有启动上下文，不在请求路径运行；每批只允许一个项目。日志不输出正文或错误载荷。

package biz

import (
	"context"
	"time"

	"go.uber.org/fx"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/log"
)

const (
	riPreheatPage   = 128 // Metadata only.
	riPreheatBatch  = 8
	riPreheatPause  = 80 * time.Millisecond
	riPreheatPoll   = 10 * time.Second
	riPreheatRepair = time.Hour
)

func registerRoundPreheat(lc fx.Lifecycle, s *RoundInsightService) {
	if s.index == nil {
		return
	}
	var cancel context.CancelFunc
	done := make(chan struct{})
	lc.Append(fx.Hook{
		OnStart: func(context.Context) error {
			var ctx context.Context
			ctx, cancel = context.WithCancel(context.Background())
			go func() {
				defer close(done)
				s.runRoundPreheat(ctx)
			}()
			return nil
		},
		OnStop: func(ctx context.Context) error {
			if cancel == nil {
				return nil
			}
			cancel()
			select {
			case <-done:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	})
}

func riPreheatWait(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return ctx.Err() == nil
	}
}

// Use a stable upper bound, then advance by descending request ID. A request
// that finishes while a page is being read is picked up by the next updated-at
// sweep, even if it has an old ID. Periodic repair covers late commits.
func riPreheatRows(ctx context.Context, client *ent.Client, since, until time.Time, before int) ([]*ent.Request, error) {
	return authz.RunAsHost(ctx, client, "round-index-preheat-metadata", func(host context.Context) ([]*ent.Request, error) {
		q := client.Request.Query().Where(
			request.ProjectIDNEQ(0), request.TraceIDNotNil(), request.HasTraceWith(trace.KindEQ(trace.KindUser)),
			request.CreatedAtGTE(until.Add(-7*24*time.Hour)), request.UpdatedAtLT(until),
			request.StatusIn(request.StatusCompleted, request.StatusFailed, request.StatusCanceled),
			request.UserAgentContainsFold("deepseek-harness"),
		)
		if !since.IsZero() {
			q = q.Where(request.UpdatedAtGTE(since))
		}
		if before > 0 {
			q = q.Where(request.IDLT(before))
		}
		return q.Select(request.FieldID, request.FieldProjectID, request.FieldUpdatedAt, request.FieldTraceID, request.FieldUserAgent).
			Order(ent.Desc(request.FieldID)).Limit(riPreheatPage).All(host)
	})
}

func riPreheatGroups(rows []*ent.Request) [][]*ent.Request {
	// Preserve newest project first without iterating over an unordered map.
	var groups [][]*ent.Request
	current := make(map[int]int)
	for _, r := range rows {
		if r.ProjectID <= 0 || r.TraceID <= 0 || roundClient(r.UserAgent, "") != "harness" {
			continue
		}
		i, ok := current[r.ProjectID]
		if !ok || len(groups[i]) == riPreheatBatch {
			i = len(groups)
			current[r.ProjectID] = i
			groups = append(groups, make([]*ent.Request, 0, riPreheatBatch))
		}
		groups[i] = append(groups[i], r)
	}
	return groups
}

func (s *RoundInsightService) preheatRoundPage(ctx context.Context, since, until time.Time, before int) (next, scanned, indexed int, err error) {
	rows, err := riPreheatRows(ctx, s.db, since, until, before)
	if err != nil {
		return 0, 0, 0, err
	}
	if len(rows) == riPreheatPage {
		next = rows[len(rows)-1].ID
	}
	for _, group := range riPreheatGroups(rows) {
		if !riPreheatWait(ctx, riPreheatPause) {
			return next, scanned, indexed, ctx.Err()
		}
		batch, cancel := context.WithTimeout(ctx, 30*time.Second)
		n, primeErr := authz.RunAsHost(batch, s.db, "round-index-preheat-project", func(host context.Context) (int, error) {
			return s.primeTurns(contexts.WithProjectID(host, group[0].ProjectID), s.db, group)
		})
		cancel()
		if primeErr != nil {
			return next, scanned, indexed, primeErr
		}
		scanned += len(group)
		indexed += n
	}
	return next, scanned, indexed, nil
}

func (s *RoundInsightService) runRoundPreheat(ctx context.Context) {
	defer func() {
		if recover() != nil {
			log.Error(ctx, "round_preheat.stopped_after_panic")
		}
	}()
	if !riPreheatWait(ctx, time.Second) {
		return
	}
	start := time.Now().UTC()
	backfill, watermark := start, start
	var before, total, newRows int
	var hotUntil time.Time
	var hotCursor int
	log.Info(ctx, "round_preheat.started", log.Int("batch", riPreheatBatch))
	for ctx.Err() == nil {
		now := time.Now().UTC()
		if hotUntil.IsZero() && now.Sub(watermark) >= riPreheatPoll {
			hotUntil = now
		}
		if !hotUntil.IsZero() {
			// One page of recent updates per iteration so a busy system still
			// makes progress on the historical pass.
			next, checked, added, err := s.preheatRoundPage(ctx, watermark.Add(-2*time.Second), hotUntil, hotCursor)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Warn(ctx, "round_preheat.increment_retry")
				if !riPreheatWait(ctx, riPreheatPoll) {
					return
				}
			} else {
				if added > 0 {
					log.Info(ctx, "round_preheat.increment", log.Int("scanned", checked), log.Int("indexed", added))
				}
				hotCursor = next
				if next == 0 {
					watermark = hotUntil
					hotUntil = time.Time{}
				}
			}
		}
		if backfill.IsZero() && now.Sub(start) >= riPreheatRepair {
			start = now
			backfill = now
			total = 0
			newRows = 0
		}
		if !backfill.IsZero() {
			next, checked, added, err := s.preheatRoundPage(ctx, time.Time{}, backfill, before)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Warn(ctx, "round_preheat.backfill_retry", log.Int("scanned", total))
				if !riPreheatWait(ctx, riPreheatPoll) {
					return
				}
				continue
			}
			before = next
			total += checked
			newRows += added
			event := "round_preheat.progress"
			if next == 0 {
				event = "round_preheat.complete"
				backfill = time.Time{}
			}
			log.Info(ctx, event, log.Int("scanned", total), log.Int("indexed", newRows), log.Duration("elapsed", time.Since(start)))
			continue
		}
		if hotUntil.IsZero() && !riPreheatWait(ctx, time.Until(watermark.Add(riPreheatPoll))) {
			return
		}
	}
}
