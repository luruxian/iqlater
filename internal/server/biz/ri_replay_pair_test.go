//go:build ri_local_replay

// 职责: 校验隔离回放的两个非连续请求，输出可供浏览器回归的匿名计量数据。
// 关联文件:
//   internal/server/biz/ri_local_replay_test.go
//   internal/server/biz/ri_snapshots.go
// 注意事项: 只在无网络的临时库运行；不得导出正文、真实身份、文件名、工具名或内容指纹。

package biz

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/looplj/axonhub/internal/objects"
)

func replayPair(t *testing.T, ctx context.Context, svc *RoundInsightService, anchor objects.GUID, start time.Time, model string) {
	t.Helper()
	idx, err := svc.SessionSnapshots(ctx, anchor)
	if err != nil || idx == nil || idx.Truncated || len(idx.Rounds) != 2 {
		t.Fatal("unexpected snapshot index")
	}
	type M = map[string]any
	var samples []M
	for i, snap := range idx.Rounds {
		if snap.StepCount != 1 || snap.RequestID.ID != i+1 {
			t.Fatal("snapshot order")
		}
		d, err := svc.RoundDetail(ctx, snap.RoundID)
		if err != nil || d == nil || len(d.Calls) != 1 {
			t.Fatal("detail missing")
		}
		c := d.Calls[0]
		if c.InputTokens == nil || *c.InputTokens != []int{580961, 620433}[i] || c.RequestID != snap.RequestID {
			t.Fatal("usage mismatch")
		}
		pg, err := svc.ContextOverview(ctx, snap.RoundID)
		if err != nil || pg == nil || pg.Truncated || len(pg.Steps) != 1 || !pg.Steps[0].Available || pg.Steps[0].RequestID != c.RequestID {
			t.Fatal("page missing")
		}
		var blocks []M
		var ids []string
		images, hidden, hiddenBytes, text, inject, user := 0, 0, 0, 0, 0, 0
		for j, b := range pg.Blocks {
			if b.ID != pg.Steps[0].BlockIDs[j] {
				t.Fatal("order mismatch")
			}
			if b.Kind == "image" {
				images++
				if b.TextBytes != 0 || b.TextEstimate != 0 {
					t.Fatal("media counted as text")
				}
			}
			if b.Kind == "opaque" || b.Kind == "other" {
				hidden++
				hiddenBytes += b.Bytes
			}
			if b.Kind == "inject" {
				inject++
			}
			if b.Kind == "user" {
				user++
			}
			text += b.TextEstimate
			alias := fmt.Sprintf("b%d", j)
			ids = append(ids, alias)
			action := ""
			if strings.HasSuffix(b.Action, "attachment") {
				action = b.Action
			}
			blocks = append(blocks, M{"id": alias, "kind": b.Kind, "name": b.Kind, "file": "", "action": action, "evidence": "", "format": "", "bytes": b.Bytes, "wallMs": b.WallMs, "mediaType": "", "width": b.Width, "height": b.Height, "decodedBytes": b.DecodedBytes, "textBytes": b.TextBytes, "textEstimate": b.TextEstimate, "steps": []int{0}})
		}
		if images != 16 || inject != []int{336, 341}[i] || user != []int{33, 38}[i] || len(ids) != len(pg.Steps[0].BlockIDs) {
			t.Fatal("incomplete attribution")
		}
		t.Logf("seq=%d usage=%d text=%d blocks=%d images=%d opaque=%d hidden_bytes=%d inject=%d user=%d", i+1, *c.InputTokens, text, len(ids), images, hidden, hiddenBytes, inject, user)
		end := start.Add(c.EndedAt.Sub(c.StartedAt))
		const req = "synthetic-request-1"
		step := M{"model": model, "requestID": req, "source": "unknown", "contextLimit": 0, "outputLimit": 0, "blockIDs": ids, "available": true, "state": "ready", "event": ""}
		call := M{"requestID": req, "seq": 1, "startedAt": start, "endedAt": end, "durationMs": c.DurationMs, "firstTokenMs": c.FirstTokenMs, "gapBeforeMs": nil, "status": "completed", "modelID": model, "stream": true, "inputTokens": c.InputTokens, "cachedTokens": c.CachedTokens, "outputTokens": c.OutputTokens, "reasoningTokens": nil, "cost": nil, "attempts": []int{}, "tools": []int{}, "failure": nil}
		round := M{"id": "synthetic-round", "traceGUID": "synthetic-trace", "traceID": "synthetic", "threadID": nil, "userID": nil, "firstUserQuery": nil, "status": "completed", "estimated": false, "startedAt": start, "endedAt": end, "durationMs": d.Round.DurationMs, "callCount": 1, "modelMs": d.Round.ModelMs, "firstTokenMs": d.Round.FirstTokenMs, "gapMs": 0, "longGapMs": 0, "failedCalls": 0, "canceledCalls": 0, "retryCount": 0, "inputTokens": c.InputTokens, "cachedTokens": c.CachedTokens, "outputTokens": c.OutputTokens, "unknownUsageCalls": 0, "totalCost": nil, "models": []string{model}, "failures": []int{}, "failedMs": 0}
		samples = append(samples, M{"detail": M{"round": round, "calls": []M{call}, "toolStats": []int{}, "toolsAvailable": false, "toolAttribution": false}, "data": M{"steps": []M{step}, "blocks": blocks, "canInspect": false, "truncated": false}})
	}
	blob, err := json.Marshal(samples)
	if err != nil || os.WriteFile("/dev/shm/pair.json", blob, 0600) != nil {
		t.Fatal("cannot save safe fixture")
	}
}

// The pair alone is not sufficient to validate the actual turn boundaries.
// Only emit counts and relative step numbers from the full timeline.
func replayTimeline(t *testing.T, ctx context.Context, svc *RoundInsightService, anchor objects.GUID) {
	t.Helper()
	t0 := time.Now()
	idx, err := svc.SessionSnapshots(ctx, anchor)
	if err != nil || idx == nil || idx.Truncated || len(idx.Rounds) == 0 {
		t.Fatal("session unavailable")
	}
	last := idx.Rounds[len(idx.Rounds)-1]
	t.Logf("rounds=%d latest=%d latest_steps=%d elapsed_ms=%d", len(idx.Rounds), last.RequestID.ID, last.StepCount, time.Since(t0).Milliseconds())
	if last.RequestID.ID != 818 {
		t.Fatal("wrong latest request")
	}
	for _, target := range []int{537, 730, 790, 818} {
		found := false
		for j, snap := range idx.Rounds {
			pos := target - (snap.RequestID.ID - snap.StepCount + 1)
			if pos < 0 || pos >= snap.StepCount {
				continue
			}
			page, err := svc.ContextPage(ctx, snap.RoundID, pos)
			if err != nil || page == nil || len(page.Steps) != snap.StepCount || !page.Steps[pos].Available || page.Steps[pos].RequestID.ID != target {
				t.Fatal("snapshot alignment")
			}
			d, err := svc.RoundDetail(ctx, snap.RoundID)
			if err != nil || d == nil || len(d.Calls) != snap.StepCount || d.Calls[pos].InputTokens == nil {
				t.Fatal("missing usage")
			}
			usage := *d.Calls[pos].InputTokens
			t.Logf("seq=%d round=%d step=%d count=%d usage=%d blocks=%d", target, j+1, pos+1, snap.StepCount, usage, len(page.Steps[pos].BlockIDs))
			if want := map[int]int{537: 436853, 730: 580961, 790: 620433}[target]; want != 0 && usage != want {
				t.Fatal("usage mismatch")
			}
			found = true
			break
		}
		if !found {
			t.Fatal("target not in session")
		}
	}
}
