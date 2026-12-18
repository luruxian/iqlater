// 职责: 轮次诊断服务：按时间窗聚合每个轮次（Trace）的耗时、Token 和失败，并在查看单个轮次时按需解析工具调用与结果。
// 关联文件:
//   internal/server/biz/round_insight_types.go
//   internal/server/biz/round_insight_classify.go
//   internal/server/biz/trace.go
//   internal/server/gql/round_insight.graphql
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
// 注意事项:
//   只读 requests / request_executions / usage_logs / traces，不写库；全部走 ent 查询，权限与公司隔离由 ent 策略负责，不用原生 SQL。
//   列表只查需要的列，绝不加载 request_body；请求体只在单个轮次详情里加载首尾两条。
//   没有用量记录的调用不计入 Token（未知不是 0）；失败调用没有用量是常态。
//   “间隔”是上一次调用结束到下一次开始，包含工具执行、客户端排队和用户确认，不是工具耗时；并行调用造成的负间隔按 0 处理。
//   时间窗内调用数超过 roundInsightMaxCalls 时只分析最新的部分并在 Coverage.Truncated 标出。
//   工具信息来自本轮最后一条请求体里的历史，请求体被清理或续接（只带增量）时不可用或只能部分归属，此时返回 ToolAttribution=false。

package biz

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/requestexecution"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/ent/usagelog"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
	"github.com/looplj/axonhub/internal/tracing/clientsession"
)

const (
	roundInsightMaxCalls     = 20000
	roundInsightChunk        = 1000
	roundInsightLongGap      = 60 * time.Second
	// roundInsightIdleSplit is the gap after which two calls of one trace are different rounds. Some clients use one
	// trace for a whole session; the time a person spent away is not part of any round.
	roundInsightIdleSplit    = 30 * time.Minute
	roundQueryMaxRunes      = 300
	roundInsightDefaultLimit = 50
	roundInsightMaxLimit     = 200
)

// RoundInsightService analyzes rounds from the always-on request tables.
type RoundInsightService struct {
	*AbstractService

	requestService *RequestService
}

// NewRoundInsightService creates a RoundInsightService.
func NewRoundInsightService(client *ent.Client, requestService *RequestService) *RoundInsightService {
	return &RoundInsightService{
		AbstractService: &AbstractService{db: client},
		requestService:  requestService,
	}
}

// riCall is one request with everything needed to analyze it.
type riCall struct {
	req       *ent.Request
	execs     []*ent.RequestExecution
	usage     *ent.UsageLog
	start     time.Time
	end       time.Time
	latencyMs *int
	userID    int
}

type riTrace struct {
	id       int
	traceID  string
	threadID int
}

// ListRounds returns the summary of every round in the window and the top rounds by the requested order.
func (s *RoundInsightService) ListRounds(ctx context.Context, input RoundInsightsInput) (*RoundInsightsResult, error) {
	client := s.entFromContext(ctx)
	if client == nil {
		return nil, fmt.Errorf("ent client not found in context")
	}

	projectID, ok := contexts.GetProjectID(ctx)
	if !ok {
		return nil, xerrors.ValidationError("project is required")
	}

	if !input.EndTime.After(input.StartTime) {
		return nil, xerrors.ValidationError("endTime must be after startTime")
	}

	limit := roundInsightDefaultLimit
	if input.Limit != nil {
		limit = min(max(*input.Limit, 1), roundInsightMaxLimit)
	}

	traceIDs, truncated, err := s.windowTraceIDs(ctx, client, projectID, input)
	if err != nil {
		return nil, err
	}

	callsByTrace, err := s.loadCalls(ctx, client, traceIDs)
	if err != nil {
		return nil, err
	}

	traces, err := s.loadTraces(ctx, client, traceIDs)
	if err != nil {
		return nil, err
	}

	rounds := make([]*RoundInsight, 0, len(traceIDs))
	coverage := &RoundInsightCoverage{Truncated: truncated}

	for _, id := range traceIDs {
		for idx, calls := range splitSegments(callsByTrace[id]) {
			round, _ := buildRound(traces[id], calls, idx)
			if input.UserID != nil && (round.UserID == nil || round.UserID.ID != input.UserID.ID) {
				continue
			}

			for _, c := range calls {
				coverage.CallCount++

				if c.usage != nil {
					coverage.CallsWithUsage++
				}

				if c.latencyMs != nil {
					coverage.CallsWithLatency++
				}
			}

			rounds = append(rounds, round)
		}
	}

	summary := summarizeRounds(rounds)
	summary.Coverage = coverage

	sortRounds(rounds, lo.FromPtr(input.Sort))

	if len(rounds) > limit {
		rounds = rounds[:limit]
	}

	return &RoundInsightsResult{Summary: summary, Rounds: rounds}, nil
}

// windowTraceIDs finds the user traces that had a request in the window. The newest calls win when the window is too big.
func (s *RoundInsightService) windowTraceIDs(ctx context.Context, client *ent.Client, projectID int, input RoundInsightsInput) ([]int, bool, error) {
	q := client.Request.Query().Where(
		request.ProjectIDEQ(projectID),
		request.CreatedAtGTE(input.StartTime),
		request.CreatedAtLT(input.EndTime),
		request.TraceIDNotNil(),
		request.HasTraceWith(trace.KindEQ(trace.KindUser)),
	)
	if input.ModelID != nil && *input.ModelID != "" {
		q = q.Where(request.ModelIDEQ(*input.ModelID))
	}

	q.Select(request.FieldID, request.FieldTraceID)

	rows, err := q.Order(ent.Desc(request.FieldCreatedAt), ent.Desc(request.FieldID)).Limit(roundInsightMaxCalls + 1).All(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("failed to query window requests: %w", err)
	}

	truncated := len(rows) > roundInsightMaxCalls
	if truncated {
		rows = rows[:roundInsightMaxCalls]
	}

	seen := make(map[int]struct{}, len(rows))
	ids := make([]int, 0, len(rows))

	for _, r := range rows {
		if r.TraceID == 0 {
			continue
		}

		if _, dup := seen[r.TraceID]; dup {
			continue
		}

		seen[r.TraceID] = struct{}{}
		ids = append(ids, r.TraceID)
	}

	return ids, truncated, nil
}

func chunkInts(ids []int, size int) [][]int {
	var out [][]int

	for start := 0; start < len(ids); start += size {
		out = append(out, ids[start:min(start+size, len(ids))])
	}

	return out
}

// loadTraces loads the identity columns of the traces.
func (s *RoundInsightService) loadTraces(ctx context.Context, client *ent.Client, ids []int) (map[int]riTrace, error) {
	out := make(map[int]riTrace, len(ids))

	for _, chunk := range chunkInts(ids, roundInsightChunk) {
		q := client.Trace.Query().Where(trace.IDIn(chunk...))
		q.Select(trace.FieldID, trace.FieldTraceID, trace.FieldThreadID)

		rows, err := q.All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to query traces: %w", err)
		}

		for _, t := range rows {
			out[t.ID] = riTrace{id: t.ID, traceID: t.TraceID, threadID: t.ThreadID}
		}
	}

	return out, nil
}

// loadCalls loads every request of the traces with its executions and usage, grouped by trace in time order.
func (s *RoundInsightService) loadCalls(ctx context.Context, client *ent.Client, traceIDs []int) (map[int][]*riCall, error) {
	byTrace := make(map[int][]*riCall, len(traceIDs))
	byRequest := make(map[int]*riCall)

	var (
		requestIDs []int
		apiKeyIDs  = map[int]struct{}{}
	)

	for _, chunk := range chunkInts(traceIDs, roundInsightChunk) {
		q := client.Request.Query().Where(request.TraceIDIn(chunk...))
		q.Select(
			request.FieldID, request.FieldCreatedAt, request.FieldUpdatedAt, request.FieldAPIKeyID, request.FieldUserID,
			request.FieldProjectID, request.FieldTraceID, request.FieldModelID, request.FieldFormat, request.FieldStatus,
			request.FieldStream, request.FieldMetricsLatencyMs, request.FieldMetricsFirstTokenLatencyMs,
		)

		reqs, err := q.Order(ent.Asc(request.FieldCreatedAt), ent.Asc(request.FieldID)).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to query round requests: %w", err)
		}

		for _, r := range reqs {
			c := newRiCall(r)
			byTrace[r.TraceID] = append(byTrace[r.TraceID], c)
			byRequest[r.ID] = c
			requestIDs = append(requestIDs, r.ID)

			if r.APIKeyID != 0 {
				apiKeyIDs[r.APIKeyID] = struct{}{}
			}
		}
	}

	for _, chunk := range chunkInts(requestIDs, roundInsightChunk) {
		eq := client.RequestExecution.Query().Where(requestexecution.RequestIDIn(chunk...))
		eq.Select(
			requestexecution.FieldID, requestexecution.FieldCreatedAt, requestexecution.FieldRequestID, requestexecution.FieldChannelID,
			requestexecution.FieldStatus, requestexecution.FieldResponseStatusCode, requestexecution.FieldErrorMessage,
			requestexecution.FieldMetricsLatencyMs, requestexecution.FieldMetricsFirstTokenLatencyMs,
		)

		execs, err := eq.Order(ent.Asc(requestexecution.FieldID)).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to query round executions: %w", err)
		}

		for _, e := range execs {
			if c := byRequest[e.RequestID]; c != nil {
				c.execs = append(c.execs, e)
			}
		}

		uq := client.UsageLog.Query().Where(usagelog.RequestIDIn(chunk...))
		uq.Select(
			usagelog.FieldID, usagelog.FieldRequestID, usagelog.FieldPromptTokens, usagelog.FieldCompletionTokens,
			usagelog.FieldPromptCachedTokens, usagelog.FieldCompletionReasoningTokens, usagelog.FieldTotalCost,
		)

		logs, err := uq.Order(ent.Asc(usagelog.FieldID)).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to query round usage logs: %w", err)
		}

		// A request may have several usage logs; the last one belongs to the attempt that answered the client.
		for _, l := range logs {
			if c := byRequest[l.RequestID]; c != nil {
				c.usage = l
			}
		}
	}

	owners, err := s.loadAPIKeyOwners(ctx, client, lo.Keys(apiKeyIDs))
	if err != nil {
		return nil, err
	}

	for _, c := range byRequest {
		switch {
		case c.req.UserID != nil:
			c.userID = *c.req.UserID
		default:
			c.userID = owners[c.req.APIKeyID]
		}
	}

	return byTrace, nil
}

func (s *RoundInsightService) loadAPIKeyOwners(ctx context.Context, client *ent.Client, ids []int) (map[int]int, error) {
	out := make(map[int]int, len(ids))

	for _, chunk := range chunkInts(ids, roundInsightChunk) {
		q := client.APIKey.Query().Where(apikey.IDIn(chunk...))
		q.Select(apikey.FieldID, apikey.FieldUserID)

		keys, err := q.All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to query api key owners: %w", err)
		}

		for _, k := range keys {
			out[k.ID] = k.UserID
		}
	}

	return out, nil
}

func newRiCall(r *ent.Request) *riCall {
	c := &riCall{req: r, start: r.CreatedAt}

	if r.MetricsLatencyMs != nil {
		v := int(*r.MetricsLatencyMs)
		c.latencyMs = &v
	}

	switch {
	case c.latencyMs != nil:
		c.end = r.CreatedAt.Add(time.Duration(*c.latencyMs) * time.Millisecond)
	case r.Status == request.StatusCompleted || r.Status == request.StatusFailed || r.Status == request.StatusCanceled:
		c.end = r.UpdatedAt
	default:
		c.end = r.CreatedAt
	}

	if c.end.Before(c.start) {
		c.end = c.start
	}

	return c
}

func toIntPtr(v *int64) *int {
	if v == nil {
		return nil
	}

	i := int(*v)

	return &i
}

// sortCalls orders calls by start time, then by request id.
func sortCalls(calls []*riCall) {
	sort.SliceStable(calls, func(i, j int) bool {
		if calls[i].start.Equal(calls[j].start) {
			return calls[i].req.ID < calls[j].req.ID
		}

		return calls[i].start.Before(calls[j].start)
	})
}

// splitSegments sorts the calls of one trace and cuts them wherever a gap reaches roundInsightIdleSplit.
func splitSegments(calls []*riCall) [][]*riCall {
	if len(calls) == 0 {
		return nil
	}

	sortCalls(calls)

	var (
		segments [][]*riCall
		current  []*riCall
		prevEnd  time.Time
	)

	for _, c := range calls {
		if len(current) > 0 && c.start.Sub(prevEnd) >= roundInsightIdleSplit {
			segments = append(segments, current)
			current = nil
		}

		current = append(current, c)

		if c.end.After(prevEnd) {
			prevEnd = c.end
		}
	}

	return append(segments, current)
}

// buildRound turns the calls of one round into the round row and the per-call rows.
// The first segment of a trace is identified by the trace; later segments are identified by their first request,
// because they have no id of their own.
func buildRound(tr riTrace, calls []*riCall, segment int) (*RoundInsight, []*RoundCall) {
	sortCalls(calls)

	id := objects.GUID{Type: ent.TypeTrace, ID: tr.id}
	if segment > 0 {
		id = objects.GUID{Type: ent.TypeRequest, ID: calls[0].req.ID}
	}

	round := &RoundInsight{
		ID:        id,
		TraceID:   tr.traceID,
		CallCount: len(calls),
		StartedAt: calls[0].start,
		EndedAt:   calls[0].end,
		traceDBID: tr.id,
	}

	if tr.threadID != 0 {
		round.ThreadID = &objects.GUID{Type: ent.TypeThread, ID: tr.threadID}
	}

	if uid := calls[0].userID; uid != 0 {
		round.UserID = &objects.GUID{Type: ent.TypeUser, ID: uid}
	}

	failures := map[RoundInsightFailureCount]int{}
	models := []string{}
	roundCalls := make([]*RoundCall, 0, len(calls))

	var (
		prevEnd   time.Time
		cost      float64
		costKnown bool
	)

	for i, c := range calls {
		call := &RoundCall{
			RequestID: objects.GUID{Type: ent.TypeRequest, ID: c.req.ID},
			Seq:       i + 1,
			StartedAt: c.start,
			EndedAt:   c.end,
			DurationMs: func() *int {
				if c.latencyMs != nil {
					return c.latencyMs
				}

				return nil
			}(),
			Status:   string(c.req.Status),
			ModelID:  c.req.ModelID,
			Stream:   c.req.Stream,
			Attempts: []*RoundAttempt{},
			Tools:    []*RoundToolCall{},
		}

		if c.req.Stream {
			call.FirstTokenMs = toIntPtr(c.req.MetricsFirstTokenLatencyMs)
		}

		if i > 0 {
			gap := int(c.start.Sub(prevEnd) / time.Millisecond)
			if gap < 0 {
				gap = 0
			}

			call.GapBeforeMs = &gap
			round.GapMs += gap

			if time.Duration(gap)*time.Millisecond >= roundInsightLongGap {
				round.LongGapMs += gap
			}
		}

		if c.end.After(prevEnd) {
			prevEnd = c.end
		}

		if c.end.After(round.EndedAt) {
			round.EndedAt = c.end
		}

		if c.latencyMs != nil {
			round.ModelMs += *c.latencyMs
		}

		if call.FirstTokenMs != nil {
			round.FirstTokenMs += *call.FirstTokenMs
		}

		if !lo.Contains(models, c.req.ModelID) {
			models = append(models, c.req.ModelID)
		}

		if c.usage != nil {
			in, cached, out, reasoning := int(c.usage.PromptTokens), int(c.usage.PromptCachedTokens), int(c.usage.CompletionTokens), int(c.usage.CompletionReasoningTokens)
			round.usageCalls++
			call.InputTokens, call.CachedTokens, call.OutputTokens, call.ReasoningTokens = &in, &cached, &out, &reasoning
			round.InputTokens += in
			round.CachedTokens += cached
			round.OutputTokens += out

			if c.usage.TotalCost != nil {
				call.Cost = c.usage.TotalCost
				cost += *c.usage.TotalCost
				costKnown = true
			}
		} else if c.req.Status == request.StatusCompleted {
			round.UnknownUsageCalls++
		}

		if c.req.Status == request.StatusFailed || c.req.Status == request.StatusCanceled {
			round.FailedCalls++
		}

		if len(c.execs) > 1 {
			round.RetryCount += len(c.execs) - 1
		}

		var lastFailure *RoundFailure

		for n, e := range c.execs {
			att := &RoundAttempt{
				Number:       n + 1,
				Status:       string(e.Status),
				StatusCode:   e.ResponseStatusCode,
				DurationMs:   toIntPtr(e.MetricsLatencyMs),
				FirstTokenMs: toIntPtr(e.MetricsFirstTokenLatencyMs),
			}
			if e.ChannelID != 0 {
				att.ChannelID = &objects.GUID{Type: ent.TypeChannel, ID: e.ChannelID}
			}

			if e.Status != requestexecution.StatusCompleted {
				layer, class := classifyExecutionFailure(string(e.Status), e.ResponseStatusCode, e.ErrorMessage)
				f := &RoundFailure{Layer: layer, Class: class, StatusCode: e.ResponseStatusCode}

				if msg := sanitizeRoundMessage(e.ErrorMessage); msg != "" {
					f.Message = &msg
				}

				att.Failure, lastFailure = f, f
				failures[RoundInsightFailureCount{Layer: layer, Class: class, Confidence: RoundConfidenceCertain}]++

				if e.MetricsLatencyMs != nil {
					round.FailedMs += int(*e.MetricsLatencyMs)
				}
			}

			call.Attempts = append(call.Attempts, att)
		}

		if c.req.Status == request.StatusFailed || c.req.Status == request.StatusCanceled {
			if lastFailure == nil {
				// The request ended without any failed execution, for example it was refused before reaching an upstream.
				class := RoundClassOther
				if c.req.Status == request.StatusCanceled {
					class = RoundClassCanceled
				}

				lastFailure = &RoundFailure{Layer: RoundLayerUpstream, Class: class}
				failures[RoundInsightFailureCount{Layer: RoundLayerUpstream, Class: class, Confidence: RoundConfidenceCertain}]++
			}

			call.Failure = lastFailure
		}

		roundCalls = append(roundCalls, call)
	}

	round.DurationMs = int(round.EndedAt.Sub(round.StartedAt) / time.Millisecond)
	round.Models = models
	round.Failures = sortedFailureCounts(failures)

	if costKnown {
		round.TotalCost = &cost
	}

	return round, roundCalls
}

func sortedFailureCounts(m map[RoundInsightFailureCount]int) []*RoundInsightFailureCount {
	out := make([]*RoundInsightFailureCount, 0, len(m))

	for k, n := range m {
		out = append(out, &RoundInsightFailureCount{Layer: k.Layer, Class: k.Class, Confidence: k.Confidence, Count: n})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}

		if out[i].Layer != out[j].Layer {
			return out[i].Layer < out[j].Layer
		}

		if out[i].Class != out[j].Class {
			return out[i].Class < out[j].Class
		}

		return out[i].Confidence < out[j].Confidence
	})

	return out
}

// roundIsAnomalous reports whether a round had a failure other than a client cancel.
func roundIsAnomalous(r *RoundInsight) bool {
	for _, f := range r.Failures {
		if f.Class != RoundClassCanceled {
			return true
		}
	}

	return false
}

func roundFailureTotal(r *RoundInsight) int {
	n := 0
	for _, f := range r.Failures {
		n += f.Count
	}

	return n
}

// percentileInt returns the nearest-rank percentile of an ascending slice.
func percentileInt(sorted []int, p float64) int {
	if len(sorted) == 0 {
		return 0
	}

	idx := int(math.Ceil(p*float64(len(sorted)))) - 1

	return sorted[min(max(idx, 0), len(sorted)-1)]
}

func summarizeRounds(rounds []*RoundInsight) *RoundInsightSummary {
	s := &RoundInsightSummary{RoundCount: len(rounds), Failures: []*RoundInsightFailureCount{}}

	durations := make([]int, 0, len(rounds))
	tokens := make([]int, 0, len(rounds))
	failures := map[RoundInsightFailureCount]int{}

	for _, r := range rounds {
		durations = append(durations, r.DurationMs)
		s.CallCount += r.CallCount
		s.ModelMs += r.ModelMs
		s.GapMs += r.GapMs
		s.LongGapMs += r.LongGapMs
		s.InputTokens += r.InputTokens
		s.CachedTokens += r.CachedTokens
		s.OutputTokens += r.OutputTokens

		if r.usageCalls > 0 {
			tokens = append(tokens, r.InputTokens+r.OutputTokens)
		}

		if roundIsAnomalous(r) {
			s.AnomalyRoundCount++
		}

		for _, f := range r.Failures {
			failures[RoundInsightFailureCount{Layer: f.Layer, Class: f.Class, Confidence: f.Confidence}] += f.Count
		}
	}

	sort.Ints(durations)
	sort.Ints(tokens)

	s.DurationP50Ms = percentileInt(durations, 0.50)
	s.DurationP95Ms = percentileInt(durations, 0.95)
	s.TokensPerRoundMedian = percentileInt(tokens, 0.50)
	s.Failures = sortedFailureCounts(failures)

	return s
}

func sortRounds(rounds []*RoundInsight, by string) {
	less := func(i, j int) bool { return rounds[i].DurationMs > rounds[j].DurationMs }

	switch strings.ToLower(by) {
	case "tokens":
		less = func(i, j int) bool {
			return rounds[i].InputTokens+rounds[i].OutputTokens > rounds[j].InputTokens+rounds[j].OutputTokens
		}
	case "anomalies":
		less = func(i, j int) bool {
			a, b := roundFailureTotal(rounds[i]), roundFailureTotal(rounds[j])
			if a != b {
				return a > b
			}

			return rounds[i].DurationMs > rounds[j].DurationMs
		}
	case "started_at":
		less = func(i, j int) bool { return rounds[i].StartedAt.After(rounds[j].StartedAt) }
	}

	sort.SliceStable(rounds, less)
}

// RoundDetail returns one round with per-call timing, attempts and tool results. The id is a round id: a trace id for the
// first (or only) round of a trace, or a request id for a later round. It returns nil when the round is not visible.
func (s *RoundInsightService) RoundDetail(ctx context.Context, id objects.GUID) (*RoundInsightDetail, error) {
	client := s.entFromContext(ctx)
	if client == nil {
		return nil, fmt.Errorf("ent client not found in context")
	}

	traceDBID, wantRequest := id.ID, 0

	if id.Type == ent.TypeRequest {
		q := client.Request.Query().Where(request.IDEQ(id.ID))
		q.Select(request.FieldID, request.FieldTraceID)

		r, err := q.Only(ctx)
		if err != nil {
			if ent.IsNotFound(err) {
				return nil, nil
			}

			return nil, fmt.Errorf("failed to resolve round request: %w", err)
		}

		traceDBID, wantRequest = r.TraceID, r.ID
	}

	traces, err := s.loadTraces(ctx, client, []int{traceDBID})
	if err != nil {
		return nil, err
	}

	tr, ok := traces[traceDBID]
	if !ok {
		return nil, nil
	}

	callsByTrace, err := s.loadCalls(ctx, client, []int{traceDBID})
	if err != nil {
		return nil, err
	}

	segments := splitSegments(callsByTrace[traceDBID])
	if len(segments) == 0 {
		return nil, nil
	}

	segment := 0

	if wantRequest != 0 {
		segment = -1

		for i, seg := range segments {
			if seg[0].req.ID == wantRequest {
				segment = i
				break
			}
		}

		if segment < 0 {
			return nil, nil
		}
	}

	calls := segments[segment]
	round, roundCalls := buildRound(tr, calls, segment)
	detail := &RoundInsightDetail{Round: round, Calls: roundCalls, ToolStats: []*RoundToolStat{}}

	s.attachTools(ctx, client, calls, detail)

	return detail, nil
}

// FirstUserQuery returns the human message that opened the round: the last user message of the round's first request,
// because every request carries the whole conversation and the new message is always the last one. id is a round id.
func (s *RoundInsightService) FirstUserQuery(ctx context.Context, id objects.GUID) (*string, error) {
	client := s.entFromContext(ctx)
	if client == nil {
		return nil, fmt.Errorf("ent client not found in context")
	}

	firstRequestID := id.ID

	if id.Type == ent.TypeTrace {
		q := client.Request.Query().Where(request.TraceIDEQ(id.ID))
		q.Select(request.FieldID)

		first, err := q.Order(ent.Asc(request.FieldCreatedAt), ent.Asc(request.FieldID)).First(ctx)
		if err != nil {
			if ent.IsNotFound(err) {
				return nil, nil
			}

			return nil, fmt.Errorf("failed to find the first request of the round: %w", err)
		}

		firstRequestID = first.ID
	}

	spans, ok := s.requestSpans(ctx, client, firstRequestID)
	if !ok {
		return nil, nil
	}

	return roundHumanQuery(spans), nil
}

// roundHumanQuery picks the newest message a person wrote. Clients wrap or prepend their own context to user
// messages (system reminders, environment info), so those are removed and messages that were only context are skipped.
func roundHumanQuery(spans []Span) *string {
	for i := len(spans) - 1; i >= 0; i-- {
		if spans[i].Type != "user_query" || spans[i].Value == nil || spans[i].Value.UserQuery == nil {
			continue
		}

		text, ok := clientsession.HumanText(spans[i].Value.UserQuery.Text)
		if !ok {
			continue
		}

		if runes := []rune(text); len(runes) > roundQueryMaxRunes {
			text = string(runes[:roundQueryMaxRunes]) + "…"
		}

		return &text
	}

	return nil
}

// toolItem is one tool call found in the conversation history together with its result, when it came back.
type toolItem struct {
	name   string
	result toolResultAnalysis
}

// attachTools reads the conversation history carried by the first and last completed requests of the round
// and fills tool outcomes. It never fails the detail: a missing body just means tools are unavailable.
func (s *RoundInsightService) attachTools(ctx context.Context, client *ent.Client, calls []*riCall, detail *RoundInsightDetail) {
	completed := make([]int, 0, len(calls))

	for i, c := range calls {
		if c.req.Status == request.StatusCompleted {
			completed = append(completed, i)
		}
	}

	if len(completed) == 0 {
		return
	}

	firstSpans, ok := s.requestSpans(ctx, client, calls[completed[0]].req.ID)
	if !ok {
		return
	}

	detail.ToolsAvailable = true

	lastSpans := firstSpans

	if len(completed) > 1 {
		if lastSpans, ok = s.requestSpans(ctx, client, calls[completed[len(completed)-1]].req.ID); !ok {
			detail.ToolsAvailable = false
			return
		}
	}

	groups := toolGroups(roundSpans(firstSpans, lastSpans))
	if len(groups) > len(completed) || len(groups) < len(completed)-1 {
		// The history does not line up with the calls, so individual calls cannot be told apart.
		detail.ToolAttribution = false
		detail.ToolStats = aggregateToolStats(groups)
		addToolFailures(detail.Round, groups)

		return
	}

	detail.ToolAttribution = true

	for i, group := range groups {
		call := detail.Calls[completed[i]]
		for _, it := range group {
			call.Tools = append(call.Tools, toRoundToolCall(it))
		}
	}

	detail.ToolStats = aggregateToolStats(groups)
	addToolFailures(detail.Round, groups)
}

// requestSpans loads one request body and returns the spans of the conversation it carries.
func (s *RoundInsightService) requestSpans(ctx context.Context, client *ent.Client, requestID int) ([]Span, bool) {
	full, err := client.Request.Get(ctx, requestID)
	if err != nil {
		return nil, false
	}

	body, err := s.requestService.LoadRequestBody(ctx, full)
	if err != nil || len(body) == 0 || string(body) == "{}" || string(body) == "null" {
		return nil, false
	}

	full.RequestBody = body

	seg, err := requestToSegment(ctx, full)
	if err != nil || seg == nil {
		return nil, false
	}

	return seg.RequestSpans, true
}

// roundSpans returns the spans added during the round: what the last request carries beyond the first request's history.
// When the history was rewritten, it falls back to everything after the last user query.
func roundSpans(first, last []Span) []Span {
	if len(first) <= len(last) {
		prefix := true

		for i := range first {
			if spanToKey(first[i]) != spanToKey(last[i]) {
				prefix = false
				break
			}
		}

		if prefix {
			return last[len(first):]
		}
	}

	for i := len(last) - 1; i >= 0; i-- {
		if last[i].Type == "user_query" {
			return last[i+1:]
		}
	}

	return nil
}

// toolGroups splits the spans into the tool calls of each assistant turn, matched with their results.
func toolGroups(spans []Span) [][]toolItem {
	// A client may return one result as several parts (Codex sends a timing line and a JSON body), and the
	// conversion turns each part into its own span with the same call id, so the parts are joined before judging.
	type joinedResult struct {
		text    strings.Builder
		hasText bool
		isError bool
	}

	results := map[string]*joinedResult{}

	for _, sp := range spans {
		if sp.Type != "tool_result" || sp.Value == nil || sp.Value.ToolResult == nil {
			continue
		}

		tr := sp.Value.ToolResult

		jr := results[tr.ToolCallID]
		if jr == nil {
			jr = &joinedResult{}
			results[tr.ToolCallID] = jr
		}

		jr.isError = jr.isError || tr.IsError

		if tr.Text != nil {
			if jr.hasText {
				jr.text.WriteString("\n")
			}

			jr.text.WriteString(*tr.Text)

			jr.hasText = true
		}
	}

	var (
		groups  [][]toolItem
		current []toolItem
	)

	flush := func() {
		if len(current) > 0 {
			groups = append(groups, current)
			current = nil
		}
	}

	// Parallel tool calls are consecutive tool_use spans. A tool_use that follows a tool_result belongs to the next
	// assistant turn even when no text span separates them.
	sawResult := false

	for _, sp := range spans {
		if sp.Type != "tool_use" || sp.Value == nil || sp.Value.ToolUse == nil {
			if sp.Type == "tool_result" {
				sawResult = true
			} else {
				flush()

				sawResult = false
			}

			continue
		}

		if sawResult {
			flush()

			sawResult = false
		}

		use := sp.Value.ToolUse

		var analysis toolResultAnalysis
		if res, found := results[use.ID]; found {
			var text *string

			if res.hasText {
				joined := res.text.String()
				text = &joined
			}

			analysis = analyzeToolResult(use.Name, text, res.isError, true)
		} else {
			analysis = analyzeToolResult(use.Name, nil, false, false)
		}

		current = append(current, toolItem{name: use.Name, result: analysis})
	}

	flush()

	return groups
}

func toRoundToolCall(it toolItem) *RoundToolCall {
	call := &RoundToolCall{
		Name:        it.name,
		Outcome:     it.result.Outcome,
		Confidence:  it.result.Confidence,
		ExitCode:    it.result.ExitCode,
		WallTimeMs:  it.result.WallTimeMs,
		ResultChars: it.result.ResultChars,
	}

	if it.result.FailureClass != "" {
		fc := it.result.FailureClass
		call.FailureClass = &fc
	}

	return call
}

func aggregateToolStats(groups [][]toolItem) []*RoundToolStat {
	byName := map[string]*RoundToolStat{}
	order := []string{}

	for _, g := range groups {
		for _, it := range g {
			st := byName[it.name]
			if st == nil {
				st = &RoundToolStat{Name: it.name}
				byName[it.name] = st
				order = append(order, it.name)
			}

			st.Calls++

			switch {
			case it.result.Outcome == RoundOutcomeFailure && it.result.Confidence == RoundConfidenceCertain:
				st.CertainFailures++
			case it.result.Outcome == RoundOutcomeFailure:
				st.InferredFailures++
			case it.result.Outcome == RoundOutcomeRunning:
				st.Running++
			case it.result.Outcome == RoundOutcomeUnknown:
				st.Unknown++
			}

			if it.result.WallTimeMs != nil {
				total := *it.result.WallTimeMs
				if st.WallTimeMs != nil {
					total += *st.WallTimeMs
				}

				st.WallTimeMs = &total
			}
		}
	}

	out := make([]*RoundToolStat, 0, len(order))
	for _, name := range order {
		out = append(out, byName[name])
	}

	sort.SliceStable(out, func(i, j int) bool { return out[i].Calls > out[j].Calls })

	return out
}

// addToolFailures adds the tool-layer failures to the round's failure counts.
func addToolFailures(round *RoundInsight, groups [][]toolItem) {
	counts := map[RoundInsightFailureCount]int{}

	for _, f := range round.Failures {
		counts[RoundInsightFailureCount{Layer: f.Layer, Class: f.Class, Confidence: f.Confidence}] = f.Count
	}

	for _, g := range groups {
		for _, it := range g {
			if it.result.Outcome == RoundOutcomeFailure {
				counts[RoundInsightFailureCount{Layer: RoundLayerTool, Class: it.result.FailureClass, Confidence: it.result.Confidence}]++
			}
		}
	}

	round.Failures = sortedFailureCounts(counts)
}
