// 职责: 从可信的消息来源、角色和已知客户端包装识别用户、注入、技能和摘要。
// 关联文件:
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/ri_estimate.go
//   internal/tracing/clientsession/humanturn.go
// 注意事项: 不把任意来源名称、插件名或路径写入目录；拆分只改变归属，不改变原消息总估算。

package biz

import (
	"regexp"
	"strings"

	"github.com/tidwall/gjson"
)

type riMessageOrigin struct {
	kind, evidence, skill string
	explicit              bool
}

func riOrigin(role string, source gjson.Result) riMessageOrigin {
	switch role {
	case "system", "assistant":
		return riMessageOrigin{kind: role, evidence: "message"}
	case "developer":
		return riMessageOrigin{kind: "inject", evidence: "developer_message"}
	case "user":
		kind, form := source.Get("kind"), source.Get("form")
		if kind.Type == gjson.String && kind.Str != "" || form.Type == gjson.String {
			origin := riMessageOrigin{kind: "inject", evidence: "message_source", explicit: true}
			switch kind.Str {
			case "user":
				if form.Type != gjson.String {
					origin.kind = "user"
				}
			case "skill-invocation", "skill", "skill-content", "skill_instructions":
				origin.kind = "skill"
				origin.skill = riSafeName(source.Get("name").Str)
			case "skill-catalog", "skill_catalog", "available_skills":
				origin.kind = "skill_catalog"
			case "compact-summary", "compact_summary", "compaction", "context_summary", "summary":
				origin.kind = "summary"
			}
			return origin
		}
		return riMessageOrigin{kind: "user", evidence: "message"}
	}
	return riMessageOrigin{}
}

func (o riMessageOrigin) media(b riBlock) riBlock {
	if b.Action == "attachment" {
		switch o.kind {
		case "inject", "summary":
			b.Action = "inject_attachment"
		case "skill", "skill_catalog":
			b.Action = "skill_attachment"
		case "system", "assistant":
			b.Action = o.kind + "_attachment"
		}
	}
	return b
}

var (
	riAgentMessage   = regexp.MustCompile(`(?s)^(?:Agent \S+ sent a message:|Background subagent \S+ finished\b|background job .+? finished \[status:|The user changed the approval policy from |A user or an automated program interacted with window )`)
	riIDEContext     = regexp.MustCompile(`(?s)^\s*# Context from my IDE setup:\s+.*?\n## My request for Codex:\s*`)
	riCodexSkillName = regexp.MustCompile(`^<skill>\s*<name>([^<>]{1,63})</name>`)
	riCodexCatalog   = regexp.MustCompile(`(?im)^[ \t]*###[ \t]+Available[ \t]+skills:?[ \t]*\r?$`)
	riCodexImage     = regexp.MustCompile(`^<image[ \t]+name=\[Image #[0-9]+\][ \t]+path="[^"\r\n]+"[ \t]*>$`)
	riContextTag     = regexp.MustCompile(`(?s)<user_query>.*?</user_query>|<system-reminder(?:\s[^>]*)?>.*?</system-reminder>|<environment_context>.*?</environment_context>|<user_instructions>.*?</user_instructions>|<session-context(?:\s[^>]*)?>.*?</session-context>|<turn_aborted>.*?</turn_aborted>|<user_shell_command>.*?</user_shell_command>|<task-notification>.*?</task-notification>|<subagent-notification>.*?</subagent-notification>|# AGENTS\.md instructions for [^\n]+\s+<INSTRUCTIONS>.*?</INSTRUCTIONS>`)
	riSummaryTag     = regexp.MustCompile(`^<system-reminder\s[^>]*\bdata-role=["']compact-summary["']`)
)

func (o riMessageOrigin) block(text string) riBlock {
	b := riBlock{Kind: o.kind, Text: text, Format: "text", Bytes: len(text), Evidence: o.evidence}
	switch o.kind {
	case "summary":
		b.Name, b.Action = "compact", "compact"
	case "skill", "skill_catalog":
		b.Format = "markdown"
		b.Name = o.skill
		trimmed := strings.TrimSpace(text)
		if b.Name != "" {
			return b
		}
		if m := riCodexSkillName.FindStringSubmatch(trimmed); m != nil {
			b.Name = riSafeName(m[1])
		} else if tag, _, ok := strings.Cut(trimmed, ">"); ok && strings.HasPrefix(tag, "<skill") {
			if match := riSkillName.FindStringSubmatch(tag); match != nil {
				b.Name = riSafeName(match[1])
			}
		}
	}
	return b
}

func riIsSkillCatalog(wrapper string) bool {
	if strings.HasPrefix(wrapper, "<available_skills") || strings.HasPrefix(wrapper, "<skill_catalog") {
		return true
	}
	// The plural Codex wrapper lists available skills. A singular instruction
	// wrapper or a named skill body may quote the same heading as an example.
	if !strings.HasPrefix(wrapper, "<skills_instructions") {
		return false
	}
	_, body, _ := strings.Cut(wrapper, ">")
	return riCodexCatalog.MatchString(strings.TrimSuffix(body, "</skills_instructions>"))
}

func riSplitSkills(out []riBlock, origin riMessageOrigin, text string) []riBlock {
	if text == "" {
		return out
	}
	trimmed := strings.TrimSpace(text)
	if origin.kind == "user" && !strings.HasPrefix(trimmed, "<skill") && !strings.HasPrefix(trimmed, "<available_skills") {
		return append(out, origin.block(text))
	}
	start := 0
	for _, loc := range riSkillsTag.FindAllStringIndex(text, 8192) {
		if loc[0] > start && strings.TrimSpace(text[start:loc[0]]) != "" {
			out = append(out, origin.block(text[start:loc[0]]))
			start = loc[0]
		}
		kind := riMessageOrigin{kind: "skill", evidence: "skill_injection"}
		if riIsSkillCatalog(text[loc[0]:loc[1]]) {
			kind.kind, kind.evidence = "skill_catalog", "skill_catalog"
		}
		end := loc[1]
		if strings.TrimSpace(text[end:]) == "" {
			end = len(text)
		}
		out = append(out, kind.block(text[start:end]))
		start = end
	}
	if start < len(text) {
		out = append(out, origin.block(text[start:]))
	}
	return out
}

func riSplitMessage(origin riMessageOrigin, text string) []riBlock {
	if origin.kind == "assistant" || origin.explicit && origin.kind != "inject" {
		return []riBlock{origin.block(text)}
	}
	if origin.kind == "user" {
		injected := riMessageOrigin{kind: "inject", evidence: "injected_context"}
		// Codex emits each image delimiter as its own text part. Do not change
		// the source of the image itself, adjacent user prose, or quoted tags.
		trimmed := strings.TrimSpace(text)
		if trimmed == "</image>" || riCodexImage.MatchString(trimmed) {
			return []riBlock{injected.block(text)}
		}
		if loc := riIDEContext.FindStringIndex(text); loc != nil {
			out := []riBlock{injected.block(text[:loc[1]])}
			if loc[1] < len(text) {
				out = append(out, origin.block(text[loc[1]:]))
			}
			return out
		}
		if strings.HasPrefix(text, "Image ") && strings.Contains(text, "Normalized copy (read-only") {
			origin = injected
		}
	}
	if !strings.Contains(text, "<") {
		return []riBlock{origin.block(text)}
	}
	var out []riBlock
	start := 0
	for _, loc := range riContextTag.FindAllStringIndex(text, 8192) {
		wrapper := text[loc[0]:loc[1]]
		before := text[start:loc[0]]
		// A quoted example in a sentence is not a client wrapper. Accept
		// leading/standalone blocks and the trailing reminders Harness appends.
		if strings.TrimSpace(before) != "" && !strings.HasSuffix(before, "\n") && !strings.HasPrefix(wrapper, "<user_query>") &&
			!(strings.HasPrefix(wrapper, "<system-reminder") && (strings.TrimSpace(text[loc[1]:]) == "" || strings.HasPrefix(text[loc[1]:], "<"))) {
			continue
		}
		if strings.TrimSpace(before) != "" {
			out = riSplitSkills(out, origin, before)
			start = loc[0]
		}
		end := loc[1]
		if strings.TrimSpace(text[end:]) == "" {
			end = len(text)
		}
		fragment := text[start:end]
		switch {
		case strings.HasPrefix(wrapper, "<user_query>"):
			out = append(out, origin.block(fragment))
		case riSummaryTag.MatchString(wrapper):
			out = append(out, riMessageOrigin{kind: "summary", evidence: "compact_summary_marker"}.block(fragment))
		default:
			out = riSplitSkills(out, riMessageOrigin{kind: "inject", evidence: "injected_context"}, fragment)
		}
		start = end
	}
	return riSplitSkills(out, origin, text[start:])
}

func (c *riParseCache) messageBlocks(origin riMessageOrigin, text string, size int, system *riEstimateGroup, trim bool) []riBlock {
	stats := c.measure(text)
	if stats.units == 0 {
		return []riBlock{{Kind: "opaque", Bytes: size, Action: "withheld", Evidence: "non_displayable_text", Fingerprint: riFingerprint(text), Raw: text}}
	}
	var parts []riBlock
	if stats.hidden() {
		b := origin.block("")
		b.Bytes, b.Fingerprint, b.Raw = len(text), riFingerprint(text), text
		parts = []riBlock{b}
	} else {
		parts = riSplitMessage(origin, text)
	}
	var group riEstimateGroup
	overhead, sep := riBlockTokens, 0
	if system != nil {
		overhead = riRoleTokens
		group, sep = *system, 2
	}
	for i := range parts {
		b := &parts[i]
		b.TextBytes = b.Bytes
		part := b.Text
		if len(parts) == 1 {
			part = text
		}
		if system != nil && trim {
			if i == 0 {
				part = strings.TrimLeft(part, " \t\r\n\v\f\u00a0\ufeff")
			}
			if i == len(parts)-1 {
				part = strings.TrimRight(part, " \t\r\n\v\f\u00a0\ufeff")
			}
		}
		units := stats.units
		if len(part) != len(text) {
			units = riUTF16Length(part)
		}
		if units > 0 {
			b.TextEstimate = group.add(units, overhead, sep)
			sep = 0
		}
	}
	if system != nil {
		*system = group
	}
	parts[len(parts)-1].Bytes += size - len(text)
	return parts
}
