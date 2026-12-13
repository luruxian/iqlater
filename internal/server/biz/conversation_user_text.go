// 职责: 为会话列表提取真实用户文字，跳过客户端注入的上下文。
// 关联文件:
//
//	internal/server/biz/trace.go
//	internal/server/biz/codex_session_import.go
//
// 注意事项: 只清理展示摘要，不修改原始消息、哈希或会话识别逻辑；仅剥离开头已知的上下文块。
package biz

import "strings"

func conversationUserText(text string) string {
	text = strings.TrimSpace(text)
	for text != "" {
		removed := false
		for _, tag := range []string{"environment_context", "system-reminder", "user_instructions", "session-context", "turn_aborted", "user_shell_command", "task-notification", "subagent-notification", "permissions instructions", "collaboration_mode"} {
			prefix := "<" + tag
			if !strings.HasPrefix(text, prefix) {
				continue
			}
			// A prefix must end at a tag boundary, not match ordinary names.
			if len(text) > len(prefix) && !strings.ContainsRune("> /\t\r\n", rune(text[len(prefix)])) {
				continue
			}
			end := strings.Index(text, "</"+tag+">")
			if end < 0 {
				return ""
			}
			text = strings.TrimSpace(text[end+len(tag)+3:])
			removed = true
			break
		}
		if !removed {
			break
		}
	}
	if strings.HasPrefix(text, "# AGENTS.md instructions for ") {
		return ""
	}
	return text
}

func codexConversationTitle(sessionID string, messages []CodexArchiveMessage) string {
	title := "Session " + sessionID
	for _, m := range messages {
		if m.Role == "user" {
			if text := conversationUserText(m.Text); text != "" {
				title = strings.Join(strings.Fields(text), " ")
				break
			}
		}
	}
	if r := []rune(title); len(r) > 200 {
		title = string(r[:200])
	}
	return title
}
