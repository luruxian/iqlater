// 职责: 从 Claude Code 请求正文中提取委派调用（Agent/Task/Skill）、子代理 agentId 与 fork 标记。
// 关联文件:
//   internal/server/biz/round_session_links.go
//   internal/server/biz/cc_links.go
// 注意事项:
//   同一调用在累积历史里重复出现，去重交给 cc_links.go。
//   只保留指纹和短名称，不保留 prompt 或工具结果原文。

package biz

import (
	"crypto/sha256"
	"regexp"
	"strings"

	"github.com/tidwall/gjson"
)

var ccAgentIDPattern = regexp.MustCompile(`agentId: (a[0-9a-f]{16})`)

const ccForkedMarker = "(forked execution)"

type ccDelegation struct {
	toolUseID string
	name      string   // description, truncated to 80 runes
	digest    [32]byte // sha256(strings.TrimSpace(prompt))
}

type ccSkillCall struct{ toolUseID, skill string }

type ccTurn struct {
	delegations []ccDelegation
	skills      []ccSkillCall
	agentIDs    map[string]string // tool_use_id -> agentId
	forked      map[string]bool   // tool_use_id -> result is a forked execution
}

func ccToolUseID(v gjson.Result) (string, bool) {
	id := v.String()
	return id, id != "" && len(id) <= 256
}

func ccText(content gjson.Result) string {
	if content.Type == gjson.String {
		return content.String()
	}
	var parts []string
	content.ForEach(func(_, block gjson.Result) bool {
		if block.Get("type").String() == "text" {
			parts = append(parts, block.Get("text").String())
		}
		return true
	})
	return strings.Join(parts, "\n")
}

func parseCCTurn(body []byte) ccTurn {
	var out ccTurn
	messages := gjson.GetBytes(body, "messages")
	if !messages.IsArray() {
		return out
	}
	agents := make(map[string]bool)
	var results []gjson.Result
	messages.ForEach(func(_, msg gjson.Result) bool {
		content := msg.Get("content")
		if !content.IsArray() {
			return true
		}
		role := msg.Get("role").String()
		content.ForEach(func(_, block gjson.Result) bool {
			switch block.Get("type").String() {
			case "tool_use":
				if role != "assistant" {
					return true
				}
				id, ok := ccToolUseID(block.Get("id"))
				if !ok {
					return true
				}
				input := block.Get("input")
				switch block.Get("name").String() {
				case "Agent", "Task":
					prompt := strings.TrimSpace(input.Get("prompt").String())
					if prompt == "" {
						return true
					}
					name := strings.TrimSpace(input.Get("description").String())
					if r := []rune(name); len(r) > 80 {
						name = string(r[:80]) + "…"
					}
					agents[id] = true
					out.delegations = append(out.delegations, ccDelegation{strings.Clone(id), strings.Clone(name), sha256.Sum256([]byte(prompt))})
				case "Skill":
					if skill := strings.TrimSpace(input.Get("skill").String()); skill != "" {
						out.skills = append(out.skills, ccSkillCall{strings.Clone(id), strings.Clone(skill)})
					}
				}
			case "tool_result":
				if role == "user" {
					results = append(results, block)
				}
			}
			return true
		})
		return true
	})
	for _, r := range results {
		id, ok := ccToolUseID(r.Get("tool_use_id"))
		if !ok {
			continue
		}
		text := ccText(r.Get("content"))
		if agents[id] {
			if m := ccAgentIDPattern.FindStringSubmatch(text); m != nil {
				if out.agentIDs == nil {
					out.agentIDs = make(map[string]string)
				}
				out.agentIDs[strings.Clone(id)] = strings.Clone(m[1])
			}
		}
		if strings.Contains(text, ccForkedMarker) {
			if out.forked == nil {
				out.forked = make(map[string]bool)
			}
			out.forked[strings.Clone(id)] = true
		}
	}
	return out
}

// ccPromptDigest fingerprints a subagent's task: the first text of its first
// user message that is not client-injected context.
func ccPromptDigest(body []byte) ([32]byte, bool) {
	var zero [32]byte
	first := gjson.GetBytes(body, "messages.0")
	if first.Get("role").String() != "user" {
		return zero, false
	}
	content := first.Get("content")
	if content.Type == gjson.String {
		if text := strings.TrimSpace(content.String()); text != "" {
			return sha256.Sum256([]byte(text)), true
		}
		return zero, false
	}
	var digest [32]byte
	found := false
	content.ForEach(func(_, block gjson.Result) bool {
		if block.Get("type").String() != "text" {
			return true
		}
		text := strings.TrimSpace(block.Get("text").String())
		if text == "" || strings.HasPrefix(text, "<system-reminder") {
			return true
		}
		digest, found = sha256.Sum256([]byte(text)), true
		return false
	})
	return digest, found
}
