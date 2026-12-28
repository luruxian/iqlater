//go:build ri_local_replay

// 职责: 仅在显式启用的无网络临时库上回放超长轮次，输出不含正文的数值夹具。
// 关联文件:
//   internal/server/biz/ri_context.go
//   internal/server/biz/round_insight.go
//   internal/server/biz/trace_test.go
//   internal/server/biz/ri_attribution_replay_test.go
// 注意事项: 禁止连接实际业务库；所有数字 ID 均重编，时间为虚拟起点，禁止输出存储数据。

package biz

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/pgtest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRILocalReplay(t *testing.T) {
	replayContext(t, "replay")
}

func TestRILocalReplayPair(t *testing.T) {
	replayContext(t, "pair")
}

func TestRILocalTrace(t *testing.T) {
	replayContext(t, "timeline")
}

func replayContext(t *testing.T, scope string) {
	if os.Getenv("RI_LOCAL_REPLAY") != "tmpfs-only" || os.Getenv("AXONHUB_TEST_PG_DSN") != "postgres://postgres@127.0.0.1:5432/ri_local_tmpfs?sslmode=disable" {
		t.Skip("requires explicitly isolated local database")
	}
	started := time.Now()
	client, db := pgtest.NewClientDB(t)
	svc, _ := setupTestTraceService(t, client)
	s := NewRoundInsightService(client, svc.requestService)
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	pr := client.Project.Create().SetName("replay").SaveX(ctx)
	ctx = contexts.WithProjectID(ctx, pr.ID)
	tr := client.Trace.Create().SetProjectID(pr.ID).SetTraceID("replay").SetKind(trace.KindUser).SaveX(ctx)
	count, size := 103, 475623107
	switch scope {
	case "pair":
		count, size = 2, 12517191
	case "timeline":
		count, size = 818, 2865987930
	case "replay":
	default:
		t.Fatal("invalid staging scope")
	}
	rows, err := db.QueryContext(ctx, `SELECT seq,manifest,ms,tt,offsetms,p,c,o FROM public.`+scope+`_calls ORDER BY seq`)
	if err != nil {
		t.Fatal("missing staging table")
	}
	defer rows.Close()
	start := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	model := "demo/unknown"
	n := 0
	volume := 0
	for rows.Next() {
		var seq, ms, tt, offset int
		var p, c, o int64
		var manifest []byte
		if rows.Scan(&seq, &manifest, &ms, &tt, &offset, &p, &c, &o) != nil {
			t.Fatal("scan failed")
		}
		var m requestBodyManifest
		if json.Unmarshal(manifest, &m) != nil {
			t.Fatal("not a manifest")
		}
		volume += m.Size
		n++
		if seq != n {
			t.Fatal("order")
		}
		at := start.Add(time.Duration(offset) * time.Millisecond)
		status := request.StatusCompleted
		if scope == "timeline" && p < 0 {
			status = request.StatusCanceled
		}
		r, err := client.Request.Create().SetProjectID(pr.ID).SetTraceID(tr.ID).SetFormat("openai/responses").SetStream(true).SetModelID(model).SetUserAgent("DeepSeek-Harness").SetCreatedAt(at).SetUpdatedAt(at.Add(time.Duration(ms) * time.Millisecond)).SetMetricsLatencyMs(int64(ms)).SetMetricsFirstTokenLatencyMs(int64(tt)).SetRequestBodyChunked(scope != "timeline" || seq != 1).SetRequestBody(objects.JSONRawMessage(manifest)).SetStatus(status).Save(ctx)
		if err != nil || r.ID != n {
			t.Fatal("local request insertion failed")
		}
		if status == request.StatusCanceled {
			continue
		}
		_, err = client.UsageLog.Create().SetRequestID(r.ID).SetProjectID(pr.ID).SetModelID(model).SetPromptTokens(p).SetPromptCachedTokens(c).SetCompletionTokens(o).SetTotalTokens(p + o).Save(ctx)
		if err != nil {
			t.Fatal("usage insertion failed")
		}
	}
	if rows.Err() != nil || n != count || volume != size {
		t.Fatalf("scope mismatch: calls=%d volume=%d", n, volume)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO request_body_chunks(id,project_id,hash,data) SELECT seq,$1,h,chunk FROM public.`+scope+`_chunks`, pr.ID)
	if err != nil {
		t.Fatal("cannot seed chunks")
	}
	_, err = db.ExecContext(ctx, `INSERT INTO request_body_chunk_refs(request_id,position,chunk_id) SELECT reqseq,pos,chunkseq FROM public.`+scope+`_refs`)
	if err != nil {
		t.Fatal("cannot seed refs")
	}
	t.Logf("staging_ms=%d bytes=%d", time.Since(started).Milliseconds(), volume)
	id := objects.GUID{Type: ent.TypeTrace, ID: tr.ID}
	if scope == "timeline" {
		replayTimeline(t, ctx, s, id)
		if os.Getenv("RI_ATTRIBUTION_REPLAY") == "1" {
			replayAttribution(t, ctx, client, db, s, id)
		}
		return
	}
	if scope == "pair" {
		replayPair(t, ctx, s, id, start, model)
		return
	}
	if os.Getenv("RI_PERF6") == "1" {
		timeIndexedReplay(t, ctx, client, s, id, start, model)
		return
	}
	if os.Getenv("RI_TIME_ONLY") == "1" {
		in := RoundInsightsInput{StartTime: start.Add(-time.Minute), EndTime: start.Add(24 * time.Hour)}
		for pass := 1; pass <= 2; pass++ {
			t0 := time.Now()
			result, err := s.ListRounds(ctx, in)
			if err != nil || result.Summary.CallCount != 103 {
				t.Fatal("list failed")
			}
			t.Logf("list_pass=%d elapsed_ms=%d cached_turns=%d", pass, time.Since(t0).Milliseconds(), s.turns.Len())
		}
		t0 := time.Now()
		ids, _, err := s.windowTraceIDs(ctx, client, pr.ID, in)
		if err != nil {
			t.Fatal("window failed")
		}
		t1 := time.Now()
		all, err := s.loadCalls(ctx, client, ids)
		if err != nil {
			t.Fatal("calls failed")
		}
		t2 := time.Now()
		s.turns.Purge()
		parts, err := s.sessionSegments(ctx, client, all[tr.ID], riTrace{id: tr.ID, traceID: tr.TraceID, kind: tr.Kind}, roundAgents{})
		if err != nil || len(parts) != 1 {
			t.Fatal("segments failed")
		}
		t3 := time.Now()
		_, err = s.sessionSegments(ctx, client, all[tr.ID], riTrace{id: tr.ID, traceID: tr.TraceID, kind: tr.Kind}, roundAgents{})
		if err != nil {
			t.Fatal("warm segments failed")
		}
		t.Logf("window_ms=%d load_calls_ms=%d cold_segment_ms=%d warm_segment_us=%d", t1.Sub(t0).Milliseconds(), t2.Sub(t1).Milliseconds(), t3.Sub(t2).Milliseconds(), time.Since(t3).Microseconds())
		for pass := 1; pass <= 2; pass++ {
			t0 = time.Now()
			d, err := s.RoundDetail(ctx, id)
			if err != nil || d == nil {
				t.Fatal("detail failed")
			}
			t1 = time.Now()
			o, err := s.ContextOverview(ctx, id)
			if err != nil || o == nil {
				t.Fatal("overview failed")
			}
			t.Logf("detail_pass=%d round_detail_ms=%d first_context_page_ms=%d", pass, t1.Sub(t0).Milliseconds(), time.Since(t1).Milliseconds())
		}
		return
	}
	ts := time.Now()
	overview, err := s.ContextOverview(ctx, id)
	if err != nil || overview == nil {
		t.Fatal("overview failed")
	}
	t.Logf("overview_ms=%d steps=%d", time.Since(ts).Milliseconds(), len(overview.Steps))
	if len(overview.Steps) != n {
		t.Fatal("segment count")
	}
	if !overview.Steps[n-1].Available || overview.Steps[0].State != "deferred" {
		t.Fatal("initial state invalid")
	}
	type M = map[string]any
	steps := make([]M, n)
	blocks := []M{}
	aliases := map[string]int{}
	membership := []map[int]bool{}
	images := make([]int, n)
	imageBytes, textEstimates := make([]int, n), make([]int, n)
	toolImages := make([]int, n)
	loaded := make([][]string, n)
	ts = time.Now()
	for begin := 0; begin < n; begin += 8 {
		pg, err := s.ContextPage(ctx, id, begin)
		if err != nil || pg == nil || pg.Truncated || len(pg.Steps) != n {
			t.Fatal("page missing")
		}
		for _, b := range pg.Blocks {
			j, seen := aliases[b.ID]
			if !seen {
				j = len(blocks)
				aliases[b.ID] = j
				membership = append(membership, map[int]bool{})
				name := b.Kind
				switch b.Name {
				case "read", "write", "exec", "pwsh", "grep", "glob", "sleep", "skill", "apply_patch", "edit", "send_message", "subagent", "subagent_fork", "job_output", "todo_write", "web_fetch", "web_search":
					name = b.Name
				}
				media := ""
				switch b.MediaType {
				case "image/png", "image/jpeg", "image/webp", "image/gif", "image", "png", "jpeg", "webp", "gif":
					media = b.MediaType
				}
				blocks = append(blocks, M{"id": fmt.Sprintf("b%d", j), "kind": b.Kind, "name": name, "file": "", "action": b.Action, "evidence": b.Evidence, "format": b.Format, "bytes": b.Bytes, "wallMs": b.WallMs, "mediaType": media, "width": b.Width, "height": b.Height, "decodedBytes": b.DecodedBytes, "textBytes": b.TextBytes, "textEstimate": b.TextEstimate})
			}
			for _, i := range b.Steps {
				if !membership[j][i] {
					textEstimates[i] += b.TextEstimate
				}
				if !membership[j][i] && b.Kind == "image" {
					images[i]++
					imageBytes[i] += b.Bytes
					if b.TextBytes != 0 || b.TextEstimate != 0 {
						t.Fatal("media received text weight")
					}
					if b.Width == 1536 && b.Height == 1780 && b.DecodedBytes == 167164 {
						toolImages[i]++
					}
				}
				membership[j][i] = true
			}
		}
		for i, st := range pg.Steps {
			if i < begin || i >= begin+8 {
				continue
			}
			if !st.Available || st.State != "ready" || len(st.BlockIDs) == 0 {
				t.Fatalf("unavailable step %d", i+1)
			}
			for _, k := range st.BlockIDs {
				j, ok := aliases[k]
				if !ok || !membership[j][i] {
					t.Fatal("invalid references")
				}
				loaded[i] = append(loaded[i], fmt.Sprintf("b%d", j))
			}
			steps[i] = M{"model": model, "requestID": fmt.Sprintf("synthetic-request-%d", i+1), "source": "unknown", "contextLimit": 0, "outputLimit": 0, "blockIDs": loaded[i], "available": true, "state": "ready", "event": st.Event}
		}
	}
	for i, b := range blocks {
		var list []int
		for s := range membership[i] {
			list = append(list, s)
		}
		sort.Ints(list)
		b["steps"] = list
	}
	t.Logf("all_pages_ms=%d blocks=%d steps_88_to_90=%d,%d,%d step103=%d", time.Since(ts).Milliseconds(), len(blocks), len(loaded[87]), len(loaded[88]), len(loaded[89]), len(loaded[102]))
	if images[73] != 12 || toolImages[73] != 1 {
		t.Fatal("expected 11 input and one tool image")
	}
	for _, i := range []int{73, 89, 102} {
		t.Logf("step=%d images=%d tool_images=%d image_bytes=%d image_text=0 total_text_estimate=%d", i+1, images[i], toolImages[i], imageBytes[i], textEstimates[i])
	}
	t.Logf("turns=%d directory=%d", s.turns.Len(), s.directory.Len())
	ts = time.Now()
	_, segs, num, err := s.resolveRound(ctx, id)
	if err != nil || len(segs) == 0 {
		t.Fatal("no segments")
	}
	hits, turns := 0, 0
	for _, c := range segs[num].calls {
		r := c.req
		k := turnCacheKey{r.ProjectID, r.ID, r.UpdatedAt.UnixNano()}
		if v, ok := s.directory.Peek(riIndexKey{k, id, overview.CanInspect}); ok && v.expires.After(time.Now()) {
			hits++
		}
		if v, ok := s.turns.Peek(k); ok && v.expires.After(time.Now()) {
			turns++
		}
	}
	t.Logf("resolve_ms=%d hit_turns=%d hit_directory=%d", time.Since(ts).Milliseconds(), turns, hits)
	ts = time.Now()
	p90, err := s.ContextPage(ctx, id, 89)
	if err != nil || p90 == nil || !p90.Steps[89].Available || !p90.Steps[88].Available {
		t.Fatal("direct step 90 missing")
	}
	t.Logf("warm_step90_ms=%d", time.Since(ts).Milliseconds())
	ts = time.Now()
	_, err = s.ContextPage(ctx, id, 89)
	if err != nil {
		t.Fatal("repeat failed")
	}
	t.Logf("repeat_step90_ms=%d", time.Since(ts).Milliseconds())
	det, err := s.RoundDetail(ctx, id)
	if err != nil || det == nil || len(det.Calls) != n {
		t.Fatal("detail failed")
	}
	q := det.Round
	calls := []M{}
	peak := 0
	for i, c := range det.Calls {
		if c.InputTokens == nil {
			t.Fatal("usage missing")
		}
		peak = max(peak, *c.InputTokens)
		if *c.InputTokens == 416909 {
			t.Logf("image_sample_step=%d image_count=%d", i+1, images[i])
		}
		calls = append(calls, M{"requestID": steps[i]["requestID"], "seq": i + 1, "startedAt": c.StartedAt, "endedAt": c.EndedAt, "durationMs": c.DurationMs, "firstTokenMs": c.FirstTokenMs, "gapBeforeMs": c.GapBeforeMs, "status": "completed", "modelID": model, "stream": true, "inputTokens": c.InputTokens, "cachedTokens": c.CachedTokens, "outputTokens": c.OutputTokens, "reasoningTokens": nil, "cost": nil, "attempts": []int{}, "tools": []int{}, "failure": nil})
	}
	if peak != 436853 || *det.Calls[89].InputTokens != 429728 || *det.Calls[102].InputTokens != 436853 {
		t.Fatal("usage boundary mismatch")
	}
	t.Logf("peak=%d complete_steps=%d elapsed_ms=%d", peak, n, time.Since(started).Milliseconds())
	round := M{"id": "synthetic-round", "traceGUID": "synthetic-trace", "traceID": "synthetic", "threadID": nil, "userID": nil, "firstUserQuery": nil, "status": "completed", "estimated": false, "startedAt": q.StartedAt, "endedAt": q.EndedAt, "durationMs": q.DurationMs, "callCount": n, "modelMs": q.ModelMs, "firstTokenMs": q.FirstTokenMs, "gapMs": q.GapMs, "longGapMs": q.LongGapMs, "failedCalls": 0, "canceledCalls": 0, "retryCount": 0, "inputTokens": q.InputTokens, "cachedTokens": q.CachedTokens, "outputTokens": q.OutputTokens, "unknownUsageCalls": 0, "totalCost": nil, "models": []string{model}, "failures": []int{}, "failedMs": 0}
	data := M{"detail": M{"round": round, "calls": calls, "toolStats": []int{}, "toolsAvailable": false, "toolAttribution": false}, "data": M{"steps": steps, "blocks": blocks, "canInspect": false, "truncated": false}}
	blob, err := json.Marshal(data)
	if err != nil {
		t.Fatal("fixture encoding")
	}
	if os.WriteFile("/dev/shm/fixture.json", blob, 0600) != nil {
		t.Fatal("cannot emit safe fixture")
	}
}

// The wrapper verifies /tmp is tmpfs inside the isolated, no-swap container.
// Report only durations/counts; never print Go values, query text or payloads.
func timeIndexedReplay(t *testing.T, ctx context.Context, client *ent.Client, s *RoundInsightService, id objects.GUID, start time.Time, model string) {
	t.Helper()
	dir := t.TempDir()
	if !strings.HasPrefix(dir, "/tmp/") || os.Chmod(dir, 0700) != nil {
		t.Fatal("temporary private directory unavailable")
	}
	if err := s.enableIndex(dir); err != nil {
		t.Fatal("cannot enable isolated index")
	}
	var refs atomic.Int64
	client.RequestBodyChunkRef.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, q ent.Query) (ent.Value, error) { refs.Add(1); return next.Query(ctx, q) })
	}))
	window := RoundInsightsInput{StartTime: start.Add(-time.Minute), EndTime: start.Add(24 * time.Hour)}
	var baseline *RoundInsightsResult
	list := func(service *RoundInsightService, phase string, in RoundInsightsInput, expected int) {
		refs.Store(0)
		t0 := time.Now()
		result, err := service.ListRounds(ctx, in)
		us := time.Since(t0).Microseconds()
		if err != nil || result == nil || result.Summary == nil || result.Summary.CallCount != expected {
			t.Fatal("list failed: " + phase)
		}
		t.Logf("list=%s us=%d calls=%d rounds=%d refs=%d", phase, us, result.Summary.CallCount, result.Summary.RoundCount, refs.Load())
		if expected == 0 {
			if len(result.Rounds) != 0 || len(result.Sessions) != 0 {
				t.Fatal("filter mismatch")
			}
			return
		}
		if result.Summary.RoundCount != 1 || len(result.Sessions) != 1 || len(result.Rounds) != 1 || result.Rounds[0].ID != id {
			t.Fatal("round grouping changed")
		}
		if baseline == nil {
			baseline = result
		} else if !reflect.DeepEqual(result.Summary, baseline.Summary) || !reflect.DeepEqual(result.Sessions, baseline.Sessions) || !reflect.DeepEqual(result.Rounds, baseline.Rounds) {
			t.Fatal("list, summary or opening preview changed: " + phase)
		}
	}
	list(s, "cold", window, 103)
	list(s, "warm", window, 103)
	f := window
	harness := "harness"
	f.Client = &harness
	f.ModelIDs = []string{model}
	list(s, "positive_filter", f, 103)
	f.ModelIDs = []string{"nonexistent"}
	list(s, "negative_filter", f, 0)
	f = window
	f.StartTime = start.Add(-7 * 24 * time.Hour)
	list(s, "change_range", f, 103)
	var initialDetail *RoundInsightDetail
	detail := func(service *RoundInsightService, phase string) {
		refs.Store(0)
		t0 := time.Now()
		d, err := service.RoundDetail(ctx, id)
		us := time.Since(t0).Microseconds()
		if err != nil || d == nil || len(d.Calls) != 103 || d.Round.InputTokens != baseline.Summary.InputTokens || d.Round.OutputTokens != baseline.Summary.OutputTokens || d.Round.CachedTokens != baseline.Summary.CachedTokens {
			t.Fatal("detail totals mismatch")
		}
		peak := 0
		for _, c := range d.Calls {
			if c.InputTokens == nil {
				t.Fatal("usage missing")
			}
			peak = max(peak, *c.InputTokens)
		}
		if peak != 436853 || *d.Calls[89].InputTokens != 429728 || *d.Calls[73].InputTokens != 416909 {
			t.Fatal("unexpected usage")
		}
		if initialDetail == nil {
			initialDetail = d
		} else if !reflect.DeepEqual(initialDetail, d) {
			t.Fatal("detail changed: " + phase)
		}
		t.Logf("detail=%s us=%d calls=%d peak=%d refs=%d", phase, us, len(d.Calls), peak, refs.Load())
	}
	// Compare content order, category, usage estimates, dimensions and byte counts in memory.
	// Neither clear text nor content fingerprints are included in the test logs.
	var hashes [103][32]byte
	var counts [103]int
	var seen [103]bool
	check := func(p *RoundContext) {
		if p == nil || p.Truncated || len(p.Steps) != 103 {
			t.Fatal("unexpected page")
		}
		byID := map[string]*RoundContextBlock{}
		for _, b := range p.Blocks {
			byID[b.ID] = b
		}
		for i, step := range p.Steps {
			if step.State == "deferred" {
				continue
			}
			if !step.Available || step.State != "ready" || len(step.BlockIDs) == 0 || step.RequestID != initialDetail.Calls[i].RequestID {
				t.Fatal("missing context metadata")
			}
			h := sha256.New()
			images, toolImages := 0, 0
			for _, k := range step.BlockIDs {
				b := byID[k]
				if b == nil {
					t.Fatal("missing block")
				}
				item := *b
				item.Steps = nil
				encoded, err := json.Marshal(item)
				if err != nil {
					t.Fatal("metadata encoding")
				}
				h.Write(encoded)
				if b.Kind == "image" {
					images++
					if b.Action == "tool_attachment" {
						toolImages++
					}
					if b.TextBytes != 0 || b.TextEstimate != 0 {
						t.Fatal("media attribution")
					}
				}
			}
			if (i == 73 && (images != 12 || toolImages != 1)) || ((i == 89 || i == 102) && images != 13) {
				t.Fatal("attachment mismatch")
			}
			var digest [32]byte
			copy(digest[:], h.Sum(nil))
			if seen[i] && hashes[i] != digest {
				t.Fatal("block sequence changed")
			}
			seen[i] = true
			hashes[i] = digest
			counts[i] = len(step.BlockIDs)
		}
	}
	overview := func(service *RoundInsightService, phase string) {
		refs.Store(0)
		t0 := time.Now()
		p, err := service.ContextOverview(ctx, id)
		us := time.Since(t0).Microseconds()
		if err != nil {
			t.Fatal("overview failed")
		}
		check(p)
		t.Logf("overview=%s us=%d refs=%d", phase, us, refs.Load())
	}
	detail(s, "cold")
	overview(s, "cold")
	detail(s, "warm")
	overview(s, "warm")
	scan := func(service *RoundInsightService, phase string) {
		refs.Store(0)
		var elapsed int64
		for begin := 0; begin < 103; begin += 8 {
			t0 := time.Now()
			p, err := service.ContextPage(ctx, id, begin)
			elapsed += time.Since(t0).Microseconds()
			if err != nil {
				t.Fatal("page load failed")
			}
			check(p)
			for j := begin; j < min(103, begin+8); j++ {
				if !p.Steps[j].Available {
					t.Fatal("page step unavailable")
				}
			}
		}
		for _, v := range seen {
			if !v {
				t.Fatal("step incomplete")
			}
		}
		if counts[73] != 1340 || counts[87] != 1369 || counts[88] != 1371 || counts[89] != 1374 || counts[102] != 1406 {
			t.Fatal("block count mismatch")
		}
		t.Logf("full_scan=%s us=%d steps=103 step74=%d step88=%d step89=%d step90=%d step103=%d refs=%d", phase, elapsed, counts[73], counts[87], counts[88], counts[89], counts[102], refs.Load())
	}
	scan(s, "initial")
	scan(s, "warm")
	refs.Store(0)
	ts := time.Now()
	p, err := s.ContextPage(ctx, id, 89)
	us := time.Since(ts).Microseconds()
	if err != nil {
		t.Fatal("warm page failed")
	}
	check(p)
	t.Logf("warm90_us=%d refs=%d", us, refs.Load())
	files := 0
	var size int64
	if err := filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			files++
			size += info.Size()
		}
		return nil
	}); err != nil || size == 0 {
		t.Fatal("empty index")
	}
	t.Logf("index_files=%d index_bytes=%d", files, size)
	ts = time.Now()
	other := NewRoundInsightService(client, s.requestService)
	if other.enableIndex(dir) != nil {
		t.Fatal("re-open index failed")
	}
	t.Logf("restart_init_us=%d", time.Since(ts).Microseconds())
	list(other, "restart", window, 103)
	if refs.Load() != 0 {
		t.Fatal("restart unexpectedly read request chunks")
	}
	list(other, "restart_warm", window, 103)
	detail(other, "restart")
	overview(other, "restart")
	scan(other, "restart")
}
