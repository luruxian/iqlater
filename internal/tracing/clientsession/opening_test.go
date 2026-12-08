// 职责: 验证按开场内容派生摘要与开场识别器的会话、轮次编号。
// 关联文件:
//   internal/tracing/clientsession/opening.go
//   internal/tracing/clientsession/clientsession.go

package clientsession

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpeningDigest_StableAcrossTurns(t *testing.T) {
	t1 := `{"messages":[{"role":"system","content":"sys"},{"role":"user","content":"写个排序"}]}`
	t2 := `{"messages":[{"role":"system","content":"sys"},{"role":"user","content":"写个排序"},{"role":"assistant","content":"好"},{"role":"user","content":"改成降序"}]}`
	t3 := `{"messages":[{"role":"user","content":"写个排序"},{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"x","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"ok"}]}]}`
	d1, ok1 := openingDigest([]byte(t1))
	d2, ok2 := openingDigest([]byte(t2))
	d3, ok3 := openingDigest([]byte(t3))
	require.True(t, ok1 && ok2 && ok3)
	require.Equal(t, d1, d2)
	require.Equal(t, d1, d3)
	require.Len(t, d1, 64)
}

func TestOpeningDigest_IgnoresCacheControlAndTextShape(t *testing.T) {
	plain := `{"messages":[{"role":"user","content":"hi"}]}`
	marked := `{"messages":[{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral"}}]}]}`
	d1, _ := openingDigest([]byte(plain))
	d2, _ := openingDigest([]byte(marked))
	require.Equal(t, d1, d2)
}

func TestOpeningDigest_IgnoresSystemReminder(t *testing.T) {
	a := `{"messages":[{"role":"user","content":"<system-reminder>x1</system-reminder>hi"}]}`
	b := `{"messages":[{"role":"user","content":"<system-reminder>x2</system-reminder>hi"}]}`
	d1, _ := openingDigest([]byte(a))
	d2, _ := openingDigest([]byte(b))
	require.Equal(t, d1, d2)
}

func TestOpeningDigest_InjectedFirstMessageExtendsOpening(t *testing.T) {
	a := `{"messages":[{"role":"user","content":"<environment_context>cwd=/p</environment_context>"},{"role":"user","content":"任务A"}]}`
	b := `{"messages":[{"role":"user","content":"<environment_context>cwd=/p</environment_context>"},{"role":"user","content":"任务B"}]}`
	d1, _ := openingDigest([]byte(a))
	d2, _ := openingDigest([]byte(b))
	require.NotEqual(t, d1, d2)
}

func TestOpeningDigest_InjectedThenAssistantFallsBackToFirst(t *testing.T) {
	a := `{"messages":[{"role":"user","content":"<environment_context>cwd=/p</environment_context>"},{"role":"assistant","content":"ok"},{"role":"user","content":"任务A"}]}`
	only := `{"messages":[{"role":"user","content":"<environment_context>cwd=/p</environment_context>"}]}`
	d1, ok := openingDigest([]byte(a))
	require.True(t, ok)
	d2, _ := openingDigest([]byte(only))
	require.Equal(t, d1, d2)
}

func TestOpeningDigest_ImageOnlyFirstMessageIsOwnContent(t *testing.T) {
	a := `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"AAA"}}]},{"role":"user","content":"任务A"}]}`
	b := `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"AAA"}}]},{"role":"user","content":"任务B"}]}`
	d1, _ := openingDigest([]byte(a))
	d2, _ := openingDigest([]byte(b))
	require.Equal(t, d1, d2) // 图片一条就是开场，后面的消息不参与
}

func TestOpeningDigest_ResponsesInput(t *testing.T) {
	arr1 := `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`
	arr2 := `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},{"type":"function_call_output","call_id":"c","output":"x"}]}`
	d1, ok1 := openingDigest([]byte(arr1))
	d2, ok2 := openingDigest([]byte(arr2))
	require.True(t, ok1 && ok2)
	require.Equal(t, d1, d2)

	s1, _ := openingDigest([]byte(`{"input":"问题1"}`))
	s2, _ := openingDigest([]byte(`{"input":"问题2"}`))
	require.NotEqual(t, s1, s2)
}

func TestOpeningDigest_NoOpening(t *testing.T) {
	for _, body := range []string{`{"model":"m"}`, `{"messages":[]}`, `{"messages":[{"role":"system","content":"s"}]}`} {
		_, ok := openingDigest([]byte(body))
		require.False(t, ok, body)
	}
}
