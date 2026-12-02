// 职责: 用内存消息验证相邻请求的哈希链比较逻辑。
// 关联文件:
//
//	cmd/chathistory-probe/compare.go
package main

import (
	"strings"
	"testing"

	"github.com/looplj/axonhub/llm"
)

func msg(role, text string) llm.Message {
	return llm.Message{Role: role, Content: llm.MessageContent{Content: &text}}
}

func TestComparePair(t *testing.T) {
	sys, u1, a1, u2 := msg("system", "sys"), msg("user", "hello"), msg("assistant", "hi"), msg("user", "more")

	t.Run("prefix ok ignoring answers", func(t *testing.T) {
		r := comparePair([]llm.Message{sys, u1}, []llm.Message{sys, u1, a1, u2})
		if r.DivergedAt != -1 || r.EarlierCount != 2 || r.LaterCount != 3 {
			t.Fatalf("unexpected: %+v", r)
		}
	})

	t.Run("diverged on rewritten message", func(t *testing.T) {
		long := strings.Repeat("x", 200)
		r := comparePair([]llm.Message{sys, msg("user", long)}, []llm.Message{sys, msg("user", "[truncated]"), a1})
		if r.DivergedAt != 1 || r.Earlier.Length != 200 || len([]rune(r.Earlier.Preview)) != 80 || r.Later.Preview != "[truncated]" {
			t.Fatalf("unexpected: %+v", r)
		}
	})

	t.Run("later shorter", func(t *testing.T) {
		r := comparePair([]llm.Message{sys, u1}, []llm.Message{sys})
		if r.DivergedAt != 1 || r.Role != "user" {
			t.Fatalf("unexpected: %+v", r)
		}
	})
}
