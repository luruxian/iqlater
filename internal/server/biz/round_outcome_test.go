// 职责: 核对轮次终态、异常事件与取消次数在列表、会话和详情中的一致性。
// 关联文件:
//   internal/server/biz/round_insight.go
//   internal/server/biz/round_insight_pg_test.go
//   internal/server/biz/round_insight_test.go
// 注意事项: 流式输出中断不同于普通客户端取消；工具失败只在详情加载，不改变模型终态。

package biz

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/requestexecution"
	"github.com/looplj/axonhub/internal/ent/trace"
)

func TestRoundOutcomeBoundaries(t *testing.T) {
	base := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	later := base.Add(time.Second)
	success := rc(2, later, ms(100), request.StatusCompleted, exec(requestexecution.StatusCompleted, nil, "", 100))
	failed := rc(1, base, ms(100), request.StatusFailed, exec(requestexecution.StatusFailed, intp(503), "unavailable", 100))
	cancel := rc(1, base, ms(100), request.StatusCanceled, exec(requestexecution.StatusCanceled, nil, "context canceled", 100))

	for _, tc := range []struct {
		name             string
		calls            []*riCall
		status           string
		events, canceled int
	}{
		{"completed", []*riCall{success}, "completed", 0, 0},
		{"pending", []*riCall{rc(1, base, nil, request.StatusPending, exec(requestexecution.StatusPending, nil, "", 20))}, "running", 0, 0},
		{"parallel call still processing", []*riCall{success, rc(1, base, nil, request.StatusProcessing, exec(requestexecution.StatusProcessing, nil, "", 50))}, "running", 0, 0},
		{"retry still processing", []*riCall{rc(1, base, nil, request.StatusProcessing, exec(requestexecution.StatusFailed, intp(429), "rate limit", 20), exec(requestexecution.StatusProcessing, nil, "", 40))}, "running", 1, 0},
		{"canceled by client", []*riCall{cancel}, "canceled", 0, 1},
		{"canceled before dispatch", []*riCall{rc(1, base, ms(20), request.StatusCanceled)}, "canceled", 0, 1},
		{"canceled then successful request", []*riCall{success, cancel}, "partial", 0, 1},
		{"failed then successful request", []*riCall{success, failed}, "partial", 1, 0},
		{"failed request without attempt", []*riCall{rc(1, base, ms(10), request.StatusFailed)}, "failed", 1, 0},
		{"failed with recorded attempt counted once", []*riCall{failed}, "failed", 1, 0},
		{"stream interrupted", []*riCall{rc(1, base, ms(100), request.StatusCanceled, exec(requestexecution.StatusCanceled, nil, "stream ended without terminal event", 100))}, "failed", 1, 0},
		{"recovered after two failed attempts", []*riCall{rc(1, base, ms(90), request.StatusCompleted, exec(requestexecution.StatusFailed, intp(503), "unavailable", 20), exec(requestexecution.StatusFailed, intp(429), "rate limit", 30), exec(requestexecution.StatusCompleted, nil, "", 40))}, "recovered", 2, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, calls := buildRound(riTrace{id: 1}, tc.calls, 0)
			require.Equal(t, tc.status, r.Status)
			require.Equal(t, tc.canceled, r.CanceledCalls)
			require.Equal(t, tc.events, roundFailureTotal(r))
			require.Equal(t, tc.events > 0, roundIsAnomalous(r))
			if tc.events == 0 {
				require.Empty(t, r.Failures)
				require.Zero(t, r.FailedMs)
			}
			for _, c := range calls {
				for _, a := range c.Attempts {
					if a.Status == "pending" || a.Status == "processing" {
						require.Nil(t, a.Failure)
					}
				}
			}
		})
	}
}

func TestRoundInsight_OutcomeSummaryAndDetail(t *testing.T) {
	f := newRoundFixture(t)
	thread := f.client.Thread.Create().SetThreadID("outcomes").SetProjectID(f.projA).SaveX(f.ctx)
	add := func(name string, specs ...callSpec) {
		tr := f.client.Trace.Create().SetTraceID(name).SetProjectID(f.projA).SetThreadID(thread.ID).SetKind(trace.KindUser).SaveX(f.ctx)
		for i, spec := range specs {
			spec.at = time.Duration(i) * time.Second
			f.call(f.projA, tr, spec)
		}
	}
	failure := execSpec{status: requestexecution.StatusFailed, code: 503, ms: 30}
	cancellation := callSpec{status: request.StatusCanceled, latency: 60000, execs: []execSpec{{status: requestexecution.StatusCanceled, msg: "context canceled", ms: 60000}}}
	add("completed", callSpec{status: request.StatusCompleted, latency: 100, execs: ok(100), body: toolFirstBody}, callSpec{status: request.StatusCompleted, latency: 100, execs: ok(100), body: toolLastBody})
	add("running", callSpec{status: request.StatusProcessing, execs: []execSpec{{status: requestexecution.StatusProcessing}}})
	add("recovered", callSpec{status: request.StatusCompleted, latency: 100, execs: []execSpec{failure, failure, {status: requestexecution.StatusCompleted, ms: 40}}})
	add("partial", cancellation, callSpec{status: request.StatusCompleted, latency: 100, execs: ok(100)})
	add("failed", callSpec{status: request.StatusFailed, latency: 30, execs: []execSpec{failure}})
	add("canceled", cancellation)

	in := f.window()
	in.Sort = strp("anomalies")
	result, err := f.svc.ListRounds(f.ctx, in)
	require.NoError(t, err)
	require.Len(t, result.Sessions, 1)
	require.Len(t, result.Rounds, 2, "zero-event rows do not fill the leaderboard")
	require.Len(t, result.Sessions[0].Rounds, 6)
	require.Equal(t, "recovered", result.Rounds[0].TraceID)
	require.Equal(t, "failed", result.Rounds[1].TraceID, "a slow cancellation must not outrank an actual failure")
	for _, s := range []*RoundInsightSummary{result.Summary, result.Sessions[0].Summary} {
		require.Equal(t, 6, s.RoundCount)
		require.Equal(t, []int{1, 1, 1, 1, 1, 1}, []int{s.CompletedRounds, s.RunningRounds, s.RecoveredRounds, s.PartialRounds, s.FailedRounds, s.CanceledRounds})
		require.Equal(t, 2, s.CanceledCalls)
		require.Equal(t, 2, s.AnomalyRoundCount)
		require.Equal(t, 3, s.AnomalyEventCount)
		require.Len(t, s.Failures, 1)
		require.Equal(t, 3, s.Failures[0].Count)
		require.Equal(t, RoundClassUnavailable, s.Failures[0].Class)
	}
	for _, row := range result.Sessions[0].Rounds {
		require.Equal(t, row.TraceID, row.Status)
		detail, err := f.svc.RoundDetail(f.ctx, row.ID)
		require.NoError(t, err)
		require.NotNil(t, detail)
		require.Equal(t, row.Status, detail.Round.Status)
		require.Equal(t, row.CanceledCalls, detail.Round.CanceledCalls)
		if row.Status == "completed" {
			require.Empty(t, row.Failures)
			require.Len(t, detail.Round.Failures, 1)
			require.Equal(t, RoundLayerTool, detail.Round.Failures[0].Layer)
		} else {
			require.Equal(t, row.Failures, detail.Round.Failures)
		}
	}
}
