// 职责: 验证 Codex 子代理元数据解析与任务名提取。
// 关联文件:
//   internal/server/biz/cx_subagent.go

package biz

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCxTaskName(t *testing.T) {
	long := strings.Repeat("查", 81)
	for in, want := range map[string]string{
		"/root/a": "a", "/root/child/grandchild": "grandchild", "/root/a/": "a",
		"/root": "", "/root/": "", "": "", "  ": "",
		"/root/" + long: strings.Repeat("查", 80) + "…",
	} {
		require.Equal(t, want, cxTaskName(in), in)
	}
}

func TestParseCxAgent(t *testing.T) {
	require.Equal(t, cxAgent{threadID: "th-1", parentTurnID: "turn-1", name: "a"},
		parseCxAgent(`{"thread_id":"th-1","parent_turn_id":"turn-1","agent_name":"/root/a"}`))
	// 坏 JSON、非对象、字段类型不对都不能产生半截数据。
	for _, bad := range []string{"", `{"thread_id":"th-1"`, `["th-1"]`, `{"thread_id":{"x":1},"agent_name":5}`} {
		require.Equal(t, cxAgent{}, parseCxAgent(bad), bad)
	}
}
