//go:build ri_local_replay

// 职责: 在完整匿名时间线上校验会话与真实轮次的分批归因、覆盖、守恒和热缓存复读。
// 关联文件:
//   internal/server/biz/ri_local_replay_test.go
//   internal/server/biz/ri_attribution.go
//   internal/server/biz/ri_attribution_types.go
//   internal/server/biz/ri_snapshots.go
// 注意事项: 仅由已验证隔离环境的 TestRILocalTrace 显式启用；日志只输出数字，不输出名称、正文、路径或内容摘要。

package biz

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/objects"
)

func replayAttribution(t *testing.T, ctx context.Context, client *ent.Client, db *sql.DB, s *RoundInsightService, anchor objects.GUID) {
	idx, err := s.SessionSnapshots(ctx, anchor)
	if err != nil || idx == nil || idx.Truncated || len(idx.Rounds) != 40 {
		t.Fatal("unexpected session index")
	}
	// Each request was re-numbered in time order. Keep the real round boundaries,
	// not the artificial two-request sample used by the snapshot browser fixture.
	steps := make(map[objects.GUID]int, len(idx.Rounds))
	var cursor int
	for _, snap := range idx.Rounds {
		cursor += snap.StepCount
		if snap.RequestID.ID != cursor || snap.StepCount <= 0 || steps[snap.RoundID] != 0 {
			t.Fatal("non-contiguous session")
		}
		steps[snap.RoundID] = snap.StepCount
	}
	if cursor != 818 {
		t.Fatal("incomplete session")
	}
	var refs atomic.Int64
	client.RequestBodyChunkRef.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, q ent.Query) (ent.Value, error) {
			refs.Add(1)
			return next.Query(ctx, q)
		})
	}))
	// Drop the directory entries read by the snapshot test. The turn index
	// remains warm as it would be when opening a session from the list.
	s.directory.Purge()
	s.parsers.Purge()
	for _, scope := range []struct{ round, last, count, lastInput int }{
		{0, 818, 818, 654042},
		{27, 537, 103, 436853},
		{33, 730, 67, 580961},
		{38, 790, 34, 620433},
		{40, 818, 14, 654042},
	} {
		id, rounds := anchor, len(idx.Rounds)
		if scope.round != 0 {
			snap := idx.Rounds[scope.round-1]
			if snap.RequestID.ID != scope.last || snap.StepCount != scope.count {
				t.Fatal("snapshot scope changed")
			}
			id, rounds = snap.RoundID, 1
		}
		// Independent oracle: no attribution data, presentation rounding or
		// double counting cache hits. The canceled request has no usage row.
		firstSeq := scope.last - scope.count + 1
		refs.Store(0)
		start := time.Now()
		var firstMS, maxMS int64
		var batches, previous int
		for {
			before := time.Now()
			a, err := s.TokenAttribution(ctx, id, scope.round == 0, false, nil, nil)
			ms := time.Since(before).Milliseconds()
			if batches == 0 {
				firstMS = ms
			}
			maxMS = max(maxMS, ms)
			batches++
			if err != nil || a == nil || a.Total != scope.count || a.Rounds != rounds || a.Processed != min(previous+riAttributionBatch, scope.count) {
				t.Fatalf("scope=%d batch=%d previous=%d", scope.round, batches, previous)
			}
			previous = a.Processed
			var measured, input, cached, output, tail int
			err = db.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(p),0),coalesce(sum(c),0),coalesce(sum(o),0),coalesce(max(p) FILTER (WHERE seq=$2),-1)
				FROM public.timeline_calls WHERE seq BETWEEN $1 AND $2 AND p >= 0`, firstSeq, firstSeq+a.Processed-1).
				Scan(&measured, &input, &cached, &output, &tail)
			if err != nil || a.Measured != measured || a.Input != input || a.Cached != cached || a.Output != output {
				t.Fatalf("scope=%d batch=%d measured=%d input=%d cached=%d output=%d", scope.round, batches, a.Measured, a.Input, a.Cached, a.Output)
			}
			checkAttributionPage(t, a)
			if a.Processed < a.Total {
				continue
			}
			elapsed := time.Since(start).Milliseconds()
			t.Logf("scope=%d total=%d rounds=%d measured=%d covered=%d input=%d cached=%d output=%d covered_input=%d raw=%d first=%d repeated=%d rows=%d",
				scope.round, a.Total, a.Rounds, a.Measured, a.Covered, a.Input, a.Cached, a.Output, a.CoveredInput, a.Raw, a.First, a.Repeated, len(a.Rows))
			if tail != scope.lastInput || scope.round == 0 && measured != 817 || a.Covered != measured || a.CoveredInput != input || a.First <= 0 || a.Repeated <= 0 {
				t.Fatal("fixture usage differed from attribution")
			}
			if scope.count >= 34 && batches == 1 {
				t.Fatal("long scope did not paginate")
			}
			var tools, mcp, skills, files, calls int
			var noCallsTools, noCallsMCP, unusedTools, unusedMCP int
			for _, row := range a.Rows {
				if row.Position < 1 || row.Position > 8192 || row.Step < 1 || row.Step > steps[row.RoundID] || scope.round != 0 && row.RoundID != id {
					t.Fatal("invalid evidence location")
				}
				switch row.Dimension {
				case "tool":
					tools++
					calls += row.Calls
					if row.Definitions > 0 && row.Calls == 0 {
						noCallsTools++
					}
					if row.Unused {
						unusedTools++
					}
				case "mcp":
					mcp++
					if row.Definitions > 0 && row.Calls == 0 {
						noCallsMCP++
					}
					if row.Unused {
						unusedMCP++
					}
				case "skill":
					skills++
				case "file":
					files++
				}
			}
			t.Logf("scope=%d tools=%d mcp=%d skills=%d files=%d calls=%d priced=%d costed=%d", scope.round, tools, mcp, skills, files, calls, a.Priced, a.Costed)
			// A zero call count alone is not enough to label a definition unused.
			t.Logf("scope=%d no_calls_tools=%d no_calls_mcp=%d unused_tools=%d unused_mcp=%d", scope.round, noCallsTools, noCallsMCP, unusedTools, unusedMCP)
			if tools == 0 || scope.round == 0 && calls == 0 {
				t.Fatal("missing tool attribution")
			}
			// The cache may return the original pointer. Compare an immutable
			// snapshot in memory only, so any accidental mutation is detected.
			digest := replayAttributionDigest(t, a)
			reads := refs.Swap(0)
			before = time.Now()
			cachedResult, err := s.TokenAttribution(ctx, id, scope.round == 0, false, nil, nil)
			warmUS := time.Since(before).Microseconds()
			t.Logf("scope=%d batches=%d first_ms=%d max_ms=%d elapsed_ms=%d refs=%d warm_us=%d warm_refs=%d", scope.round, batches, firstMS, maxMS, elapsed, reads, warmUS, refs.Load())
			if err != nil || cachedResult == nil || digest != replayAttributionDigest(t, cachedResult) || refs.Load() != 0 {
				t.Fatal("cache miss or inconsistent final response")
			}
			break
		}
	}
	t.Log("attribution_ok=1")
}

func replayAttributionDigest(t *testing.T, a *RoundAttribution) [32]byte {
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal("cannot encode attribution")
	}
	return sha256.Sum256(b)
}

func checkAttributionPage(t *testing.T, a *RoundAttribution) {
	if a.CoveredInput != a.First+a.Repeated || a.CoveredInput > a.Input || a.Covered > a.Measured || a.Covered > a.Processed {
		t.Fatalf("processed=%d covered=%d measured=%d input=%d covered_input=%d first=%d repeated=%d", a.Processed, a.Covered, a.Measured, a.Input, a.CoveredInput, a.First, a.Repeated)
	}
	for dim, key := range []string{"category", "detail"} {
		var raw, first, repeated int
		for _, row := range a.Rows {
			if row == nil || row.First < 0 || row.Repeated < 0 || row.Raw < 0 || row.Unused && (a.Processed < a.Total || a.Truncated) {
				t.Fatal("invalid contribution row")
			}
			if row.Dimension == key {
				raw += row.Raw
				first += row.First
				repeated += row.Repeated
			}
		}
		if raw != a.Raw || first != a.First || repeated != a.Repeated {
			t.Fatalf("dim=%d processed=%d raw=%d first=%d repeated=%d expected_raw=%d expected_first=%d expected_repeated=%d", dim, a.Processed, raw, first, repeated, a.Raw, a.First, a.Repeated)
		}
	}
}
