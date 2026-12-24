// 职责: 比较冷/热上下文解析、重复历史及压缩后变更，验证调用归属与目录 ID 不漂移。
// 关联文件:
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/ri_fast_parse.go
//   internal/server/biz/ri_context.go

package biz

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/looplj/axonhub/internal/objects"
	"github.com/stretchr/testify/require"
)

func riLargeSample(images, pairs int) []byte {
	var s strings.Builder
	s.WriteString(`{"instructions":"keep the order","tools":[{"type":"function","name":"read"}],"input":[{"role":"user","content":[`)
	for i := 0; i < images; i++ {
		fmt.Fprintf(&s, `{"type":"input_image","image_url":"data:image/png;base64,%s%04d"},`, strings.Repeat("QUJD", 65536), i)
	}
	s.WriteString(`{"type":"input_text","text":"你好"}]}`)
	for i := 0; i < pairs; i++ {
		fmt.Fprintf(&s, `,{"type":"function_call","name":"read","call_id":"id-%d","arguments":"{\"path\":\"test-%d.go\"}"},{"type":"function_call_output","call_id":"id-%d","output":"Wall time: 1.5 seconds\n%d%s"}`, i, i, i, i, strings.Repeat("document line ", 180))
	}
	s.WriteString(`]}`)
	return []byte(s.String())
}

// riNoRaw 去掉 Raw 后的块切片副本：带缓存的解析会保留调用与结果的 Raw，
// 只对命中缓存的附件丢弃 Raw，因此比较时忽略 Raw。
func riNoRaw(blocks []riBlock) []riBlock {
	out := append([]riBlock(nil), blocks...)
	for i := range out {
		out[i].Raw = ""
	}
	return out
}

func TestRIFastParseMatches(t *testing.T) {
	cache := newRIParseCache()
	id := objects.GUID{Type: "Trace", ID: 12}
	for _, s := range []string{
		`{"input":[{"type":"function_call","name":"skill","arguments":"{\"name\":\"office\"}","call_id":"x"},{"type":"function_call_output","call_id":"x","output":"# Result"}]}`,
		`{"input":[{"type":"function_call","name":"read","arguments":"{\"path\":\"changed.go\"}","call_id":"x"},{"type":"function_call_output","call_id":"x","output":"# Result"}]}`,
		`{"input":[{"type":"function_call_output","call_id":"x","output":"# Result"}]}`,
		`{"input":[{"type":"function_call_output","call_id":"x","output":"[{\"type\":\"image\",\"data\":\"YWJj\"}]"}]}`,
		`{"input":[{"type":"custom_tool_call","name":"exec","call_id":"k","input":"date"},{"type":"custom_tool_call_output","call_id":"k","output":[{"type":"input_text","text":"Wall time: 3.0 seconds"},{"type":"document","file_id":"abc"}]}]}`,
		`{"system":"<available_skills>demo</available_skills>","messages":[{"role":"user","content":[{"type":"text","text":"one"},{"type":"text","text":"one"},{"type":"thinking","text":"hidden"}]}]}`,
		`{"messages":[{"role":"assistant","tool_calls":[{"id":"c","function":{"name":"mcp__test__read","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c","content":"Wall time: 1.25 seconds"}]}`,
		`{"input":`, string(riLargeSample(2, 4)),
	} {
		body := []byte(s)
		expected := parseRIContext(body)
		for i := 0; i < 2; i++ {
			got := fastRIContext(body, cache)
			require.Equal(t, riNoRaw(expected), riNoRaw(got))
			require.Equal(t, riIDs(id, expected), riIDs(id, got))
		}
	}
	require.NotEmpty(t, cache.attachments)
	require.NotEmpty(t, cache.toolAttachments)
	require.NotEmpty(t, cache.timings)
}

func TestRIFastParseConcurrentAndBounded(t *testing.T) {
	c := newRIParseCache()
	input := riLargeSample(1, 5)
	expected := parseRIContext(input)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 4; j++ {
				got := fastRIContext(input, c)
				if len(got) != len(expected) || got[2].Fingerprint != expected[2].Fingerprint {
					t.Error("cache mismatch")
				}
			}
		}()
	}
	wg.Wait()
	for i := 0; i <= riMaxTextEntries; i++ {
		c.measure(fmt.Sprint(i))
	}
	require.LessOrEqual(t, len(c.textStats), riMaxTextEntries)
	require.Equal(t, riNoRaw(expected), riNoRaw(fastRIContext(input, c)))
}

func BenchmarkRIFastParse(b *testing.B) {
	body := riLargeSample(11, 510)
	for _, run := range []struct {
		name  string
		cache *riParseCache
	}{{"uncached", nil}, {"warm", newRIParseCache()}} {
		b.Run(run.name, func(b *testing.B) {
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			fastRIContext(body, run.cache)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if len(fastRIContext(body, run.cache)) != 1034 {
					b.Fatal("sample changed")
				}
			}
		})
	}
}
