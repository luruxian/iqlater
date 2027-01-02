// 职责: 按需测量轮次洞察在加载上限处的查询次数、耗时和堆内存峰值。
// 关联文件:
//   internal/server/biz/round_load_limit.go
//   internal/server/biz/round_insight.go
//   internal/server/biz/round_insight_pg_test.go
// 注意事项:
//   仅在 AXONHUB_RI_LOAD_MEASURE=1 时运行，数据写在测试库的临时 schema 里。
//   查询次数单独统计，不计入耗时：调试 driver 会格式化每条查询的全部参数。

package biz

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
)

// measureMaxHeap keeps the concurrent run from exhausting a developer machine.
const measureMaxHeap = 8 << 30

// seedTraces stores traces that each hold calls requests one second apart, with only the newest inside windowed().
// Every request gets one execution and one usage log.
func seedTraces(f *roundFixture, traces, calls int) {
	f.t.Helper()
	db := f.client.Driver().(*entsql.Driver).DB()
	db.SetMaxOpenConns(20)

	var first, firstTrace int
	for i := range traces {
		tr := f.trace(f.projA, fmt.Sprintf("load-%d", i), trace.KindUser)
		if i == 0 {
			firstTrace = tr.ID
			first = f.call(f.projA, tr, callSpec{at: time.Second, status: request.StatusCompleted, latency: 100, usage: tokens(1000, 100), execs: ok(100)}).ID
		}
	}

	exec := func(query string, args ...any) {
		_, err := db.ExecContext(f.ctx, query, args...)
		require.NoError(f.t, err)
	}
	// n=0 is the template itself. Request IDs grow with n; n%calls is the age of the call in its trace.
	exec(`INSERT INTO requests SELECT x.* FROM requests r, generate_series(1, $2::int - 1) n,
		LATERAL jsonb_populate_record(r, jsonb_build_object('id', r.id + n, 'trace_id', $3::int + n / $4::int,
			'created_at', r.created_at - (n % $4::int) * interval '1 second',
			'updated_at', r.updated_at - (n % $4::int) * interval '1 second')) x WHERE r.id = $1`, first, traces*calls, firstTrace, calls)
	for _, table := range []string{"request_executions", "usage_logs"} {
		exec(`INSERT INTO `+table+` SELECT x.* FROM `+table+` r, generate_series(1, $2::int - 1) n,
			LATERAL jsonb_populate_record(r, jsonb_build_object('id', r.id + n, 'request_id', r.request_id + n)) x WHERE r.request_id = $1`, first, traces*calls)
	}
	for _, table := range []string{"traces", "requests", "request_executions", "usage_logs"} {
		exec(`ANALYZE ` + table)
	}
}

// tableQueries runs ListRounds once and counts all queries and those reading executions or usage logs.
func tableQueries(f *roundFixture) (total, children int) {
	f.t.Helper()
	var mu sync.Mutex
	drv := dialect.DebugWithContext(f.client.Driver(), func(_ context.Context, v ...any) {
		line := fmt.Sprint(v...)
		if !strings.Contains(line, "Query") {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		total++
		if strings.Contains(line, `FROM "request_executions"`) || strings.Contains(line, `FROM "usage_logs"`) {
			children++
		}
	})
	_, err := f.svc.ListRounds(ent.NewContext(f.ctx, ent.NewClient(ent.Driver(drv))), f.windowed())
	require.NoError(f.t, err)
	return total, children
}

// measureList runs ListRounds rounds times with readers in parallel and returns the sorted times and the heap growth at its peak.
func measureList(f *roundFixture, readers, rounds int) ([]time.Duration, uint64) {
	f.t.Helper()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	base, peak := m.HeapAlloc, m.HeapAlloc
	stop, sampled := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(sampled)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				var s runtime.MemStats
				runtime.ReadMemStats(&s)
				peak = max(peak, s.HeapAlloc)
			}
		}
	}()

	times := make([]time.Duration, readers*rounds)
	errs := make([]error, readers*rounds)
	for r := range rounds {
		var wg sync.WaitGroup
		for i := range readers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				start := time.Now()
				_, errs[r*readers+i] = f.svc.ListRounds(f.ctx, f.windowed())
				times[r*readers+i] = time.Since(start)
			}()
		}
		wg.Wait()
	}
	close(stop)
	<-sampled
	for _, err := range errs {
		require.NoError(f.t, err)
	}
	slices.Sort(times)
	return times, peak - base
}

func TestRoundLoadLimit_Measure(t *testing.T) {
	if os.Getenv("AXONHUB_RI_LOAD_MEASURE") != "1" {
		t.Skip("set AXONHUB_RI_LOAD_MEASURE=1 to measure")
	}

	tests := []struct {
		name                             string
		traces, calls, loaded, oversized int
		truncated                        bool
	}{
		{"one_oversized_trace", 1, 100000, 0, 1, true},
		{"total_at_limit", 50, 1000, 50000, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRoundFixture(t)
			start := time.Now()
			seedTraces(f, tt.traces, tt.calls)
			t.Logf("seeded in %s", time.Since(start).Round(time.Millisecond))
			require.Equal(t, tt.traces*tt.calls, f.client.Request.Query().CountX(f.ctx))

			res, err := f.svc.ListRounds(f.ctx, f.windowed())
			require.NoError(t, err)
			require.Equal(t, tt.oversized, res.OversizedTraces)
			require.Equal(t, tt.truncated, res.Summary.Coverage.Truncated)
			require.Equal(t, tt.loaded, res.Summary.Coverage.CallCount)
			require.Equal(t, tt.loaded, res.Summary.Coverage.CallsWithUsage)

			queries, children := tableQueries(f)
			require.Equal(t, tt.loaded == 0, children == 0)

			for _, run := range []struct{ readers, rounds int }{{1, 5}, {10, 2}} {
				times, heap := measureList(f, run.readers, run.rounds)
				t.Logf("readers=%d runs=%d calls=%d queries=%d median=%s max=%s heap_peak=%dMiB", run.readers, len(times), tt.loaded, queries,
					times[len(times)/2].Round(time.Millisecond), times[len(times)-1].Round(time.Millisecond), heap>>20)
				if run.readers == 1 && heap*10 > measureMaxHeap {
					t.Log("skipped 10 readers: they could exceed the memory guard")
					break
				}
			}
		})
	}
}
