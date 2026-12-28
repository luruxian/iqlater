// 职责: 单元测试 Claude Code 父请求正文与子代理首条提问的解析。
// 关联文件:
//   internal/server/biz/cc_delegation.go

package biz

import (
	"crypto/sha256"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseCCTurn(t *testing.T) {
	body := []byte(`{"messages":[
	  {"role":"user","content":"go"},
	  {"role":"assistant","content":[
	    {"type":"tool_use","id":"t1","name":"Agent","input":{"description":"Find docs","prompt":"look\n","subagent_type":"general-purpose"}},
	    {"type":"tool_use","id":"t2","name":"Task","input":{"description":"` + strings.Repeat("x", 90) + `","prompt":"p2"}},
	    {"type":"tool_use","id":"t3","name":"Skill","input":{"skill":"code-review"}},
	    {"type":"tool_use","id":"t4","name":"Bash","input":{"command":"ls"}}]},
	  {"role":"user","content":[
	    {"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"done\nagentId: a5e2a648c19f2e5ec (use SendMessage with to: 'a5e2a648c19f2e5ec')"}]},
	    {"type":"tool_result","tool_use_id":"t3","content":"Skill \"code-review\" completed (forked execution). Result: ok"},
	    {"type":"tool_result","tool_use_id":"t4","content":"agentId: a0000000000000009"}]}]}`)

	got := parseCCTurn(body)
	require.Len(t, got.delegations, 2)
	require.Equal(t, "t1", got.delegations[0].toolUseID)
	require.Equal(t, "Find docs", got.delegations[0].name)
	require.Equal(t, sha256.Sum256([]byte("look")), got.delegations[0].digest)
	require.Equal(t, strings.Repeat("x", 80)+"…", got.delegations[1].name)
	require.Equal(t, []ccSkillCall{{"t3", "code-review"}}, got.skills)
	require.Equal(t, map[string]string{"t1": "a5e2a648c19f2e5ec"}, got.agentIDs, "only results of Agent/Task calls carry agent ids")
	require.Equal(t, map[string]bool{"t3": true}, got.forked)
}

func TestCCPromptDigest(t *testing.T) {
	d, ok := ccPromptDigest([]byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>ctx</system-reminder>"},{"type":"text","text":"look\n"}]}]}`))
	require.True(t, ok)
	require.Equal(t, sha256.Sum256([]byte("look")), d)

	_, ok = ccPromptDigest([]byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>ctx</system-reminder>"}]}]}`))
	require.False(t, ok)

	d, ok = ccPromptDigest([]byte(`{"messages":[{"role":"user","content":"look"}]}`))
	require.True(t, ok)
	require.Equal(t, sha256.Sum256([]byte("look")), d)
}

func TestParseCCTurn_Garbage(t *testing.T) {
	for _, body := range []string{"{", "{}", `{"messages":"x"}`, `{"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"` + strings.Repeat("i", 300) + `","name":"Agent","input":{"prompt":"p"}}]}]}`} {
		require.Equal(t, ccTurn{}, parseCCTurn([]byte(body)), body)
		_, ok := ccPromptDigest([]byte(body))
		require.False(t, ok, body)
	}
}
