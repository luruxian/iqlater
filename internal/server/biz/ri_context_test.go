// 职责: 在隔离数据库验证上下文归因、快照、权限与跨步事件。
// 关联文件:
//   internal/server/biz/ri_context.go
//   internal/server/biz/round_insight_pg_test.go

package biz

import (
	"encoding/json"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
	"time"
)

func TestRISessionSnapshots(t *testing.T) {
	f := newRoundFixture(t)
	thread := f.client.Thread.Create().SetProjectID(f.projA).SetThreadID("snapshot").SaveX(f.ctx)
	add := func(label string) *ent.Trace {
		return f.client.Trace.Create().SetProjectID(f.projA).SetTraceID(label).SetKind(trace.KindUser).SetThreadID(thread.ID).SaveX(f.ctx)
	}
	first, second := add("early"), add("late")
	call := func(tr *ent.Trace, at time.Duration, agent string) *ent.Request {
		return f.call(f.projA, tr, callSpec{at: at, agent: agent, status: request.StatusCompleted, latency: 5})
	}
	call(first, -72*time.Hour, "codex")
	middle := call(first, 0, "codex")
	last := call(second, time.Hour, "codex")
	call(add("different-client"), 2*time.Hour, "claude-code")
	call(f.trace(f.projA, "other", trace.KindUser), 3*time.Hour, "codex")
	idx, err := f.svc.SessionSnapshots(f.ctx, traceGUID(second.ID))
	require.NoError(t, err)
	require.Len(t, idx.Rounds, 3)
	require.Equal(t, traceGUID(first.ID), idx.Rounds[0].RoundID)
	require.Equal(t, objects.GUID{Type: ent.TypeRequest, ID: middle.ID}, idx.Rounds[1].RoundID)
	require.Equal(t, last.ID, idx.Rounds[2].RequestID.ID)
	other, err := f.svc.SessionSnapshots(contexts.WithProjectID(f.ctx, f.projB), traceGUID(second.ID))
	require.NoError(t, err)
	require.Nil(t, other)
}

func TestRIContextPages(t *testing.T) {
	f := newRoundFixture(t)
	tr := f.trace(f.projA, "long", trace.KindUser)
	id := traceGUID(tr.ID)
	for i := 0; i < 103; i++ {
		f.call(f.projA, tr, callSpec{at: time.Duration(i) * time.Second, latency: 300, status: request.StatusCompleted, body: `{"input":[{"role":"user","content":[{"type":"input_text","text":"hi"},{"type":"input_image","image_url":"data:image/png;base64,QUJD"}]}]}`})
	}
	o, err := f.svc.ContextOverview(f.ctx, id)
	require.NoError(t, err)
	require.Len(t, o.Steps, 103)
	require.Equal(t, "deferred", o.Steps[89].State)
	require.True(t, o.Steps[102].Available)
	for i := 0; i < 103; i += 8 {
		page, err := f.svc.ContextPage(f.ctx, id, i)
		require.NoError(t, err)
		require.False(t, page.Truncated)
		for j := max(0, i-1); j < min(103, i+8); j++ {
			require.Equal(t, "ready", page.Steps[j].State)
			require.Equal(t, o.Steps[102].BlockIDs, page.Steps[j].BlockIDs)
		}
	}
	require.Equal(t, 103, f.svc.directory.Len())
	require.Len(t, o.Blocks, 2)
	require.Equal(t, "image", o.Blocks[1].Kind)
	require.Zero(t, o.Blocks[1].TextEstimate)
	result, err := f.svc.ContextContent(f.ctx, id, o.Steps[102].RequestID, "block", o.Blocks[1].ID)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Contains(t, result.Text, "data:image/")
}

func TestRIContextPG(t *testing.T) {
	f := newRoundFixture(t)
	tr := f.trace(f.projA, "cx-v4", trace.KindUser)
	id := traceGUID(tr.ID)
	prefix := `{"instructions":"Use the token budget wisely; contact ops@example.com","tools":[{"type":"function","name":"mcp__demo__query"}],"input":[{"role":"user","content":"review stock"}`
	second := prefix + `,{"type":"function_call","call_id":"t1","name":"skill","arguments":"{\"name\":\"inventory\"}"},{"type":"function_call_output","call_id":"t1","output":"# Inventory guide"},{"type":"function_call","call_id":"t2","name":"mcp__demo__query","arguments":"{\"api_key\":\"fakeSensitiveValue\"}"},{"type":"function_call_output","call_id":"t2","output":"3 rows"},{"type":"reasoning","text":"hidden-thought"}]}`
	add := func(i int, body, model string, p int64) *ent.Request {
		return f.call(f.projA, tr, callSpec{agent: "codex", at: time.Duration(i) * time.Second, model: model, format: "openai/responses", body: body, status: request.StatusCompleted, latency: 250, usage: tokens(p, 20), execs: ok(250)})
	}
	add(0, prefix+`]}`, "demo", 500)
	r := add(1, second, "demo", 1200)
	add(2, second, "demo", 1200)
	add(3, `{"input":[{"type":"context_summary","content":"brief summary"}]}`, "demo", 300)
	add(4, `{"input":[{"type":"compaction","content":"summary"}]}`, "demo", 100)
	add(5, `{"input":"again"}`, "demo-other", 50)
	add(6, `{}`, "demo-other", 10)
	r.Update().SetResponseBody(objects.JSONRawMessage(`{"output":"ok","password":"sample-private"}`)).SaveX(f.ctx)
	data, err := f.svc.ContextOverview(f.ctx, id)
	require.NoError(t, err)
	require.NotNil(t, data)
	require.True(t, data.CanInspect)
	require.Len(t, data.Steps, 7)
	require.False(t, data.Truncated)
	require.False(t, data.Steps[6].Available)
	require.Equal(t, "suspected", data.Steps[3].Event)
	require.Equal(t, "compact", data.Steps[4].Event)
	require.Equal(t, "model", data.Steps[5].Event)
	require.Equal(t, data.Steps[1].BlockIDs, data.Steps[2].BlockIDs)
	meta, _ := json.Marshal(data)
	for _, s := range []string{"fakeSensitiveValue", "hidden-thought", "Inventory guide", "3 rows"} {
		require.NotContains(t, string(meta), s)
	}
	req := objects.GUID{Type: ent.TypeRequest, ID: r.ID}
	seen := map[string]bool{}
	sawRaw, sawThought := false, false
	for _, b := range data.Blocks {
		if !strings.Contains(strings.Join(data.Steps[1].BlockIDs, ","), b.ID) {
			continue
		}
		seen[b.Kind] = true
		got, err := f.svc.ContextContent(f.ctx, id, req, "block", b.ID)
		require.NoError(t, err)
		require.NotNil(t, got)
		if b.Kind == "opaque" && strings.Contains(got.Text, "hidden-thought") {
			sawThought = true
		}
		if strings.Contains(got.Arguments+got.Text, "fakeSensitiveValue") {
			sawRaw = true
		}
		if b.Kind == "system" {
			require.Equal(t, "Use the token budget wisely; contact ops@example.com", got.Text)
		}
		if b.Kind == "skill" {
			require.Contains(t, got.Text, "Inventory guide")
			require.Equal(t, []int{1, 2}, b.Steps)
		}
	}
	require.True(t, sawRaw)
	require.True(t, sawThought)
	for _, k := range []string{"system", "user", "skill", "mcp_definition", "mcp_call", "mcp_result", "opaque"} {
		require.True(t, seen[k], k)
	}
	for kind, wants := range map[string][]string{
		"request":  {"fakeSensitiveValue", "hidden-thought"},
		"response": {"sample-private"},
	} {
		got, err := f.svc.ContextContent(f.ctx, id, req, kind, "")
		require.NoError(t, err)
		require.NotNil(t, got)
		for _, w := range wants {
			require.Contains(t, got.Text, w)
		}
	}
	foreign := contexts.WithProjectID(f.ctx, f.projB)
	got, err := f.svc.ContextContent(foreign, id, req, "request", "")
	require.NoError(t, err)
	require.Nil(t, got)
	for _, bad := range []string{"headers", "block"} {
		got, err = f.svc.ContextContent(f.ctx, id, req, bad, "invalid")
		require.NoError(t, err)
		require.Nil(t, got)
	}
	late := add(7200, `{"input":"later"}`, "demo-other", 10)
	got, err = f.svc.ContextContent(f.ctx, id, objects.GUID{Type: ent.TypeRequest, ID: late.ID}, "request", "")
	require.NoError(t, err)
	require.Nil(t, got)
}

// 工具结果里命中不透明或私有信封规则的文本不计入 Text，块视图必须改为返回结果原文。
func TestRIContextContentKeepsDroppedToolOutput(t *testing.T) {
	f := newRoundFixture(t)
	tr := f.trace(f.projA, "cx-dropped", trace.KindUser)
	id := traceGUID(tr.ID)
	body := `{"input":[{"role":"user","content":"go"},` +
		`{"type":"function_call","call_id":"b1","name":"bash","arguments":"{\"command\":\"curl x\"}"},` +
		`{"type":"function_call_output","call_id":"b1","output":"{\"headers\":{\"x\":\"1\"},\"status\":500}"},` +
		`{"type":"function_call","call_id":"r1","name":"read","arguments":"{\"path\":\"a.go\"}"},` +
		`{"type":"function_call_output","call_id":"r1","output":[{"type":"input_text","text":"part one"},{"type":"input_text","text":"part two \"thinking\": yes"}]}]}`
	r := f.call(f.projA, tr, callSpec{agent: "codex", model: "demo", format: "openai/responses", body: body, status: request.StatusCompleted, latency: 250, usage: tokens(100, 20), execs: ok(250)})
	data, err := f.svc.ContextOverview(f.ctx, id)
	require.NoError(t, err)
	require.NotNil(t, data)
	req := objects.GUID{Type: ent.TypeRequest, ID: r.ID}
	texts := map[string]string{}
	for _, b := range data.Blocks {
		if b.Kind != "tool_result" {
			continue
		}
		got, err := f.svc.ContextContent(f.ctx, id, req, "block", b.ID)
		require.NoError(t, err)
		require.NotNil(t, got)
		texts[b.Name] = got.Text
	}
	require.Contains(t, texts["bash"], `"headers"`)
	require.Contains(t, texts["read"], "part one")
	require.Contains(t, texts["read"], `part two \"thinking\": yes`)

	// Raw 只用于读取原文：统计字段与块 ID 不受影响。
	parsed := parseRIContext([]byte(body))
	require.Equal(t, riIDs(id, riNoRaw(parsed)), riIDs(id, parsed))
	stats := map[string][3]any{}
	for _, b := range parsed {
		if b.Kind == "tool_result" {
			stats[b.Name] = [3]any{b.Text, b.TextBytes, b.TextEstimate}
		}
	}
	// 期望值取自修复前的解析结果。
	require.Equal(t, [3]any{"", 34, 17}, stats["bash"])
	require.Equal(t, [3]any{"part one", 8, 10}, stats["read"])
}
