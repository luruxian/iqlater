// 职责: 按时间顺序列出会话内每次模型调用的上下文大小（输入 Token 及缓存拆分），供会话详情页画上下文增长。
// 关联文件:
//   internal/server/biz/thread.go
//   internal/server/gql/axonhub.graphql
//   internal/ent/schema/usage_log.go
// 注意事项:
//   没有用量记录的调用（失败、流式拿不到可信用量）返回 nil Token，前端显示为未知，不能补 0。
//   一个请求可能有多条用量记录，取最后一条，与实际返回给客户端的那次尝试一致。
//   单个会话最多返回 ThreadContextGrowthLimit 次调用，超出时标记 Truncated。

package biz

import (
	"context"
	"fmt"
	"time"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/ent/usagelog"
	"github.com/looplj/axonhub/internal/objects"
)

// ThreadContextGrowthLimit caps how many calls one thread returns.
const ThreadContextGrowthLimit = 2000

type ThreadContextCall struct {
	RequestID objects.GUID
	TraceID   *objects.GUID
	TraceKind *trace.Kind
	CreatedAt time.Time
	ModelID   string
	Format    string
	Status    request.Status
	// Token fields are nil when the call has no usage log.
	InputTokens      *int
	CachedTokens     *int
	CacheWriteTokens *int
	OutputTokens     *int
}

type ThreadContextGrowth struct {
	Calls     []*ThreadContextCall
	Truncated bool
}

func (s *ThreadService) ContextGrowth(ctx context.Context, threadID int) (*ThreadContextGrowth, error) {
	client := s.entFromContext(ctx)
	if client == nil {
		return nil, fmt.Errorf("ent client not found in context")
	}

	reqs, err := client.Request.Query().
		Where(request.HasTraceWith(trace.ThreadIDEQ(threadID))).
		Order(ent.Asc(request.FieldCreatedAt), ent.Asc(request.FieldID)).
		Limit(ThreadContextGrowthLimit + 1).
		WithTrace(func(q *ent.TraceQuery) {
			q.Select(trace.FieldID, trace.FieldKind)
		}).
		WithUsageLogs(func(q *ent.UsageLogQuery) {
			q.Order(ent.Asc(usagelog.FieldID))
		}).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to load thread calls: %w", err)
	}

	result := &ThreadContextGrowth{}
	if len(reqs) > ThreadContextGrowthLimit {
		reqs = reqs[:ThreadContextGrowthLimit]
		result.Truncated = true
	}

	result.Calls = make([]*ThreadContextCall, 0, len(reqs))
	for _, req := range reqs {
		call := &ThreadContextCall{
			RequestID: objects.GUID{Type: ent.TypeRequest, ID: req.ID},
			CreatedAt: req.CreatedAt,
			ModelID:   req.ModelID,
			Format:    req.Format,
			Status:    req.Status,
		}
		if tr := req.Edges.Trace; tr != nil {
			kind := tr.Kind
			call.TraceID = &objects.GUID{Type: ent.TypeTrace, ID: tr.ID}
			call.TraceKind = &kind
		}
		if logs := req.Edges.UsageLogs; len(logs) > 0 {
			last := logs[len(logs)-1]
			call.InputTokens = tokenCountPtr(last.PromptTokens)
			call.CachedTokens = tokenCountPtr(last.PromptCachedTokens)
			call.CacheWriteTokens = tokenCountPtr(last.PromptWriteCachedTokens)
			call.OutputTokens = tokenCountPtr(last.CompletionTokens)
		}
		result.Calls = append(result.Calls, call)
	}

	return result, nil
}

func tokenCountPtr(v int64) *int {
	i := int(v)
	return &i
}
