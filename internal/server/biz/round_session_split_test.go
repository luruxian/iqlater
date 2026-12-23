// 职责: 回归 Harness 会话拆轮、辅助请求和缺失正文降级。
// 关联文件:
//   internal/server/biz/round_session_split.go
//   internal/server/biz/round_insight.go

package biz

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
)

func TestHarnessTurn(t *testing.T) {
	body := []byte(`{"input":[
		{"role":"developer","content":"instructions"},
		{"role":"user","content":"first"},
		{"role":"assistant","content":"reply"},
		{"role":"user","content":[{"type":"input_text","text":"Image example; Normalized copy (read-only)"},{"type":"input_image","image_url":"data:..."},{"type":"input_text","text":"第二轮"}]},
		{"role":"user","content":"<system-reminder>session</system-reminder>"},
		{"role":"user","content":"The user changed the approval policy from A to B"},
		{"role":"user","content":"background job abc finished [status: completed]"},
		{"role":"user","content":"Agent client sent a message: done"},
		{"role":"user","content":"Background subagent client finished and will do no further work"},
		{"type":"function_call_output","output":"ok"}]}`)
	info := harnessTurn(body)
	require.Equal(t, 2, info.ordinal)
	require.Equal(t, "第二轮", info.query)
	require.False(t, info.auxiliary)
	info = harnessTurn([]byte(`{"messages":[{"role":"user","content":"question"},{"role":"user","content":[{"type":"tool_result","content":"result"}]}]}`))
	require.Equal(t, 1, info.ordinal)
	require.Equal(t, "question", info.query)
	info = harnessTurn([]byte(`{"input":[{"role":"user","content":[{"type":"input_text","text":"Agent lead sent a message:"},{"type":"input_text","text":"task"},{"type":"input_text","text":"Your final answer is delivered automatically if your parent is still online."}]}]}`))
	require.True(t, info.auxiliary)
	require.Zero(t, info.ordinal)
	info = harnessTurn([]byte(`{"input":[{"role":"user","content":"parent"},{"role":"user","content":"<system-reminder>You are a subagent delegated by agent lead.</system-reminder>"}]}`))
	require.True(t, info.auxiliary)
	require.Empty(t, info.query)
	info = harnessTurn([]byte(`{"input":"` + strings.Repeat("字", 400) + `"}`))
	require.Equal(t, roundQueryMaxRunes+1, len([]rune(info.query)))
}

func TestSplitHarnessCalls(t *testing.T) {
	const title = `{"input":[{"role":"user","content":"Generate the session title from this JSON array of human messages:\n[{\"seq\":8,\"text\":\"question\"}]"}]}`
	const first = `{"input":[{"role":"user","content":"question"}]}`
	const again = `{"input":[{"role":"user","content":"question"},{"role":"assistant","content":"ok"},{"role":"user","content":"question"}]}`
	const later = `{"input":[{"role":"user","content":"after compaction"}]}`
	bodies := []string{title, first, title, first, again, "", again, later, ""}
	var calls []*riCall
	for i, minute := range []int{0, 1, 2, 50, 51, 52, 53, 54, 100} {
		at := time.Unix(int64(minute)*60, 0)
		calls = append(calls, &riCall{req: &ent.Request{ID: i + 1}, start: at, end: at.Add(time.Second)})
	}
	calls[0], calls[1] = calls[1], calls[0]
	var seen []int
	segments := splitHarnessCalls(calls, func(id int) harnessTurnInfo {
		seen = append(seen, id)
		return harnessTurn([]byte(bodies[id-1]))
	})
	require.Equal(t, []int{1, 2, 3, 4, 5, 6, 7, 8, 9}, seen)
	require.Equal(t, 2, calls[0].req.ID)
	require.Len(t, segments, 4)
	require.Len(t, segments[0].calls, 4)
	require.Equal(t, "question", segments[0].query)
	require.False(t, segments[0].estimated)
	require.Len(t, segments[1].calls, 3)
	require.True(t, segments[1].estimated)
	require.Equal(t, "after compaction", segments[2].query)
	require.True(t, segments[2].estimated)
	require.True(t, segments[3].estimated)
	require.Empty(t, splitHarnessCalls(nil, nil))
}
