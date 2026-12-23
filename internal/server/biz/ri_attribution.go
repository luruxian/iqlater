// 职责: 在调用者可见的会话或轮次内按时间顺序分批归因，支持中断续查和短期汇总缓存。
// 关联文件:
//   internal/server/biz/ri_attribution_engine.go
//   internal/server/biz/ri_context.go
//   internal/server/biz/ri_snapshots.go
//   internal/server/biz/round_insight.go
//   internal/server/gql/round_insight.resolvers.go
// 注意事项: 每批先重新校验调用者可见的有序请求和用量版本，缓存不持有请求体、数据库连接或调用上下文。

package biz

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/usagelog"
	"github.com/looplj/axonhub/internal/objects"
)

const riAttributionBatch = 16

type riAttributionCall struct {
	call  *riCall
	round objects.GUID
	step  int
}

type riAttributionKey struct {
	project, user, apiKey, principal, plugin int
	anchor                                   objects.GUID
	session, inspect                         bool
}

type riAttributionJob struct {
	mu      sync.Mutex
	prefix  [32]byte
	done    int
	limited bool
	expires time.Time
	engine  *riAttributionEngine
	parser  *riParseCache
	final   *RoundAttribution
}

type riAttributionCache struct {
	jobs    *lru.Cache[riAttributionKey, *riAttributionJob]
	workers chan struct{}
}

func newRIAttributionCache() *riAttributionCache {
	jobs, _ := lru.New[riAttributionKey, *riAttributionJob](12)
	return &riAttributionCache{jobs: jobs, workers: make(chan struct{}, 2)}
}

func (s *RoundInsightService) attributionCalls(ctx context.Context, anchor objects.GUID, session bool) ([]riAttributionCall, int, bool, error) {
	var calls []riAttributionCall
	var rounds int
	var truncated bool
	appendCalls := func(id objects.GUID, group []*riCall) {
		rounds++
		for i, c := range group {
			calls = append(calls, riAttributionCall{c, id, i + 1})
		}
	}
	if session {
		idx, err := s.sessionIndex(ctx, anchor, appendCalls)
		if err != nil || idx == nil {
			return nil, 0, false, err
		}
		truncated = idx.Truncated
		// Overlapping sibling traces need request ordering, not round ordering.
		slices.SortFunc(calls, func(a, b riAttributionCall) int {
			if n := a.call.start.Compare(b.call.start); n != 0 {
				return n
			}
			return a.call.req.ID - b.call.req.ID
		})
	} else {
		_, segments, n, err := s.resolveRound(ctx, anchor)
		if err != nil || len(segments) == 0 {
			return nil, 0, false, err
		}
		appendCalls(anchor, segments[n].calls)
	}
	if len(calls) > roundInsightMaxCalls {
		calls = calls[len(calls)-roundInsightMaxCalls:]
		truncated = true
	}
	return calls, rounds, truncated, nil
}

// Revalidate the already counted prefix; a new trailing request need not discard
// an in-progress scan, but a missing, regrouped or revised earlier request must.
func riAttributionPrefix(calls []riAttributionCall) [32]byte {
	h := sha256.New()
	for _, item := range calls {
		r := item.call.req
		fmt.Fprintf(h, "%s:%d:%d:%d:%d:", item.round.Type, item.round.ID, item.step, r.ID, r.UpdatedAt.UnixNano())
		if u := item.call.usage; u != nil {
			fmt.Fprintf(h, "%d:%d:%d:%d:%d", u.ID, u.UpdatedAt.UnixNano(), u.PromptTokens, u.PromptCachedTokens, u.CompletionTokens)
		}
		h.Write([]byte{'\n'})
	}
	var digest [32]byte
	h.Sum(digest[:0])
	return digest
}

// Fetch the persisted cost breakdown only for this batch. Do not reload price
// catalogs or charge historical usage at today's prices.
func riAttributionCosts(ctx context.Context, client *ent.Client, project int, batch []riAttributionCall) error {
	byID := make(map[int]*ent.UsageLog, len(batch))
	for _, item := range batch {
		if u := item.call.usage; u != nil {
			byID[u.ID] = u
		}
	}
	if len(byID) == 0 {
		return nil
	}
	rows, err := client.UsageLog.Query().Where(usagelog.ProjectIDEQ(project), usagelog.IDIn(lo.Keys(byID)...)).
		Select(usagelog.FieldID, usagelog.FieldUpdatedAt, usagelog.FieldCostItems).All(ctx)
	if err != nil {
		return fmt.Errorf("load attribution costs: %w", err)
	}
	if len(rows) != len(byID) {
		return fmt.Errorf("attribution usage visibility changed")
	}
	for _, r := range rows {
		u := byID[r.ID]
		if !u.UpdatedAt.Equal(r.UpdatedAt) {
			return fmt.Errorf("attribution usage changed")
		}
		u.CostItems = r.CostItems
	}
	return nil
}

// TokenAttribution advances a bounded prefix per query. The UI schedules the
// next query only while visible, so no unbounded background reader survives it.
func (s *RoundInsightService) TokenAttribution(ctx context.Context, anchor objects.GUID, session, refresh bool) (*RoundAttribution, error) {
	p, ok := authz.GetPrincipal(ctx)
	if !ok {
		return nil, nil
	}
	cache := s.attribution
	select {
	case cache.workers <- struct{}{}:
		defer func() { <-cache.workers }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	calls, rounds, truncated, err := s.attributionCalls(ctx, anchor, session)
	if err != nil || len(calls) == 0 {
		return nil, err
	}
	project := calls[0].call.req.ProjectID
	key := riAttributionKey{project: project, user: lo.FromPtr(p.UserID), apiKey: lo.FromPtr(p.APIKeyID), principal: int(p.Type), plugin: p.PluginInstallationID, anchor: anchor, session: session, inspect: riCanInspect(ctx)}
	job, ok := cache.jobs.Get(key)
	if !ok {
		job = &riAttributionJob{}
		if existing, found, _ := cache.jobs.PeekOrAdd(key, job); found {
			job = existing
		}
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	valid := !refresh && time.Now().Before(job.expires) && job.limited == truncated && job.done <= len(calls) && job.prefix == riAttributionPrefix(calls[:job.done])
	if valid && job.final != nil && job.final.Rounds == rounds && job.done == len(calls) {
		return job.final, nil
	}
	if !valid || job.final != nil {
		job.engine, job.parser = newRIAttributionEngine(), newRIParseCache()
		job.done, job.final, job.limited = 0, nil, truncated
	}
	client := s.entFromContext(ctx)
	end := min(job.done+riAttributionBatch, len(calls))
	if err := riAttributionCosts(ctx, client, project, calls[job.done:end]); err != nil {
		return nil, err
	}
	for job.done < end {
		batch := calls[job.done:min(job.done+4, end)]
		ids := make([]int, len(batch))
		for i, c := range batch {
			ids[i] = c.call.req.ID
		}
		parsed, err := s.parseContextBatch(ctx, client, project, ids, job.parser)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, item := range batch {
			r := item.call.req
			row, ok := parsed[r.ID]
			if !ok || !row.updated.Equal(r.UpdatedAt) {
				return nil, fmt.Errorf("attribution request changed")
			}
		}
		for _, item := range batch {
			job.engine.add(item.call, item.round, item.step, parsed[item.call.req.ID].blocks, key.inspect)
			job.done++
		}
		job.prefix = riAttributionPrefix(calls[:job.done])
		job.expires = time.Now().Add(5 * time.Minute)
	}
	out := job.engine.result()
	out.Total, out.Processed, out.Rounds, out.CanInspect = len(calls), job.done, rounds, key.inspect
	out.Truncated = out.Truncated || truncated
	if job.done < len(calls) || out.Truncated {
		for _, row := range out.Rows {
			row.Unused = false
		}
	}
	if job.done == len(calls) {
		job.final = out
		job.engine, job.parser = nil, nil
	}
	return out, nil
}
