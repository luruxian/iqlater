// 职责: 从 Harness 累积请求历史中识别员工发言，按发言而不是工具调用拆分会话。
// 关联文件:
//   internal/server/biz/round_insight.go
//   internal/tracing/clientsession/humanturn.go
//   internal/tracing/clientsession/opening.go
// 注意事项: 不保留完整请求或图片；标题、工具结果和代理通知不能独立开启员工轮次。

package biz

import (
	"crypto/sha256"
	"strings"
	"time"

	"github.com/tidwall/gjson"

	"github.com/looplj/axonhub/internal/tracing/clientsession"
)

type harnessSegment struct {
	assignments map[string]delegation
	parentTask  [32]byte
	calls       []*riCall
	estimated   bool
	query       string
	auxiliary   bool
	// agentID is the Claude Code subagent header value, used only for linking.
	agentID string
	// cx is set for spawned Codex subagents only.
	cx *cxAgent
}

// Only keep the newest question and its position among real user messages.
// The ordinal distinguishes consecutive identical questions in cumulative input.
type harnessTurnInfo struct {
	assignments []delegation
	parentTask  [32]byte
	ordinal     int
	digest      [sha256.Size]byte
	query       string
	title       bool
	auxiliary   bool
}

func harnessTurn(body []byte) harnessTurnInfo {
	var info harnessTurnInfo
	items := gjson.GetBytes(body, "input")
	if !items.Exists() {
		items = gjson.GetBytes(body, "messages")
	}
	if items.Type == gjson.String {
		info.observe(items.String(), false)
	} else if items.IsArray() {
		items.ForEach(func(_, item gjson.Result) bool {
			if item.Get("type").String() == "function_call" {
				if d, ok := readDelegation(item); ok {
					info.assignments = append(info.assignments, d)
				}
				return true
			}
			if item.Get("role").String() != "user" {
				return true
			}
			content := item.Get("content")
			if content.Type == gjson.String {
				info.observe(content.String(), false)
				return true
			}
			var parts []string
			var media, tool bool
			content.ForEach(func(_, block gjson.Result) bool {
				switch block.Get("type").String() {
				case "tool_result", "function_call_output":
					tool = true
					return false
				case "image", "input_image", "image_url", "input_file", "document":
					media = true
				case "text", "input_text", "":
					text := block.Get("text").String()
					if marker := strings.TrimSpace(text); marker == "</image>" || riCodexImage.MatchString(marker) {
						return true
					}
					if strings.HasPrefix(text, "Image ") && strings.Contains(text, "Normalized copy (read-only") {
						return true
					}
					parts = append(parts, text)
				}
				return true
			})
			if !tool {
				if len(parts) >= 3 && strings.TrimSpace(parts[0]) == "Agent lead sent a message:" && strings.HasPrefix(strings.TrimSpace(parts[2]), "Your final answer is delivered automatically if your parent is still online") && strings.TrimSpace(parts[1]) != "" {
					info.parentTask = sha256.Sum256([]byte(strings.TrimSpace(parts[1])))
				}
				info.observe(strings.Join(parts, "\n"), media)
			}
			return true
		})
	}
	// Claude Code's own title request quotes the session; it is not a question. Harness title requests carry the
	// opening question and were handled above.
	if !info.title && clientsession.IsTitleRequest(body) {
		info.title, info.query = true, ""
	}
	if clientsession.IsSecurityCheck(body) {
		info.query = ""
	}
	// An inherited parent question is not a new question for the child.
	if info.auxiliary {
		info.query = ""
	}
	// A gjson substring may otherwise keep an entire multi-MB body alive.
	info.query = strings.Clone(info.query)
	return info
}

func (info *harnessTurnInfo) observe(raw string, media bool) {
	raw = strings.TrimSpace(raw)
	switch {
	case riCodexSkillName.MatchString(raw) && strings.Contains(raw, "<path>") && strings.HasSuffix(raw, "</skill>"):
		// The client injects a skill as a separate user item after the actual question.
		return
	case strings.HasPrefix(raw, "<system-reminder") && strings.Contains(raw, "You are a subagent delegated by agent "):
		info.auxiliary = true
		return
	case strings.HasPrefix(raw, "Agent ") && strings.Contains(raw, " sent a message:"):
		if strings.Contains(raw, "Your final answer is delivered automatically if your parent is still online") {
			info.auxiliary = true
		}
		return
	case strings.HasPrefix(raw, "background job ") && strings.Contains(raw, " finished [status:"),
		strings.HasPrefix(raw, "Background subagent ") && strings.Contains(raw, " finished"),
		strings.HasPrefix(raw, "The user changed the approval policy from "),
		strings.HasPrefix(raw, "A user or an automated program interacted with window "):
		return
	}
	if opening, ok := clientsession.HarnessTitleOpeningText(raw); ok {
		if info.ordinal == 0 {
			info.title = true
			info.query, _ = clientsession.HumanText(opening)
		}
	} else {
		text, ok := clientsession.HumanText(raw)
		if !ok && !media {
			return
		}
		info.title = false
		info.assignments = nil // Previous turns' tool calls repeat in cumulative input.
		info.ordinal++
		info.digest = sha256.Sum256([]byte(text))
		info.query = text
	}
	if runes := []rune(info.query); len(runes) > roundQueryMaxRunes {
		info.query = string(runes[:roundQueryMaxRunes]) + "…"
	}
}

func splitHarnessCalls(calls []*riCall, turnFor func(int) harnessTurnInfo) []harnessSegment {
	var segments []harnessSegment
	var last harnessTurnInfo
	var end time.Time
	var current *harnessSegment
	ordered := append([]*riCall(nil), calls...)
	sortCalls(ordered)
	for _, call := range ordered {
		turn := turnFor(call.req.ID)
		known := turn.ordinal > 0
		changed := known && last.ordinal > 0 && (turn.ordinal != last.ordinal || turn.digest != last.digest)
		// Sparse or missing histories cannot establish a boundary. Only then
		// use the idle threshold; a long-running tool alone is not a new turn.
		idle := current != nil && !turn.title && (!known || last.ordinal == 0) && call.start.Sub(end) >= roundInsightIdleSplit
		if current == nil || changed || idle {
			segments = append(segments, harnessSegment{estimated: idle || (changed && turn.ordinal <= last.ordinal)})
			current = &segments[len(segments)-1]
			last = harnessTurnInfo{}
		}
		current.calls = append(current.calls, call)
		current.auxiliary = current.auxiliary || turn.auxiliary
		if turn.parentTask != ([32]byte{}) {
			current.parentTask = turn.parentTask
		}
		for _, d := range turn.assignments {
			if current.assignments == nil {
				current.assignments = make(map[string]delegation)
			}
			current.assignments[d.id] = d
		}
		switch {
		case known:
			current.query = turn.query
			last = turn
		case turn.title:
			if last.ordinal == 0 {
				current.query = turn.query
			}
		default:
			current.estimated = true
		}
		if call.end.After(end) {
			end = call.end
		}
	}
	return segments
}
