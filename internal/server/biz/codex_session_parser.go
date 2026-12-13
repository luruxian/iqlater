// 职责: 将不可信 Codex JSONL 转换为仅用于历史归档的消息，不执行日志中的任何操作。
// 关联文件:
//
//	internal/server/biz/codex_session_import.go
//
// 注意事项: response_item 是权威消息源；event_msg 仅在没有 response_item 消息时回退，避免双计。
package biz

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxCodexImportBytes = 16 << 20
const maxCodexMessages = 10000

type CodexArchiveMessage struct {
	SourceID       string          `json:"source_id,omitempty"`
	ParentSourceID string          `json:"parent_source_id,omitempty"`
	ExplicitParent bool            `json:"-"`
	Role           string          `json:"role"`
	Content        json.RawMessage `json:"content"`
	Text           string          `json:"text"`
	Timestamp      time.Time       `json:"timestamp"`
	Hash           string          `json:"-"`
}
type CodexArchive struct {
	Provider     string                `json:"provider"`
	SessionID    string                `json:"session_id"`
	Version      string                `json:"version"`
	Source       json.RawMessage       `json:"session_source"`
	Originator   string                `json:"originator"`
	ForkedFromID string                `json:"forked_from_id,omitempty"`
	Messages     []CodexArchiveMessage `json:"messages"`
	Ignored      int                   `json:"ignored_records"`
}

func archiveHash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// ParseCodexArchive validates the entire file before any database mutation.
func ParseCodexArchive(data []byte) (*CodexArchive, error) {
	if len(data) == 0 || len(data) > MaxCodexImportBytes {
		return nil, fmt.Errorf("JSONL must contain 1 to %d bytes", MaxCodexImportBytes)
	}
	if !utf8.Valid(data) || bytes.Contains(data, []byte{0}) {
		return nil, fmt.Errorf("JSONL must be UTF-8 without NUL characters")
	}
	out := &CodexArchive{}
	var fallback []CodexArchiveMessage
	scanner := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	scanner.Buffer(make([]byte, 4096), MaxCodexImportBytes)
	line := 0
	for scanner.Scan() {
		line++
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		var rec struct {
			Type      string          `json:"type"`
			Timestamp string          `json:"timestamp"`
			Payload   json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil || rec.Type == "" || len(rec.Payload) == 0 {
			return nil, fmt.Errorf("invalid Codex record at line %d", line)
		}
		if rec.Type == "session_meta" {
			var meta struct {
				ID           string          `json:"id"`
				SessionID    string          `json:"session_id"`
				Version      string          `json:"cli_version"`
				Source       json.RawMessage `json:"source"`
				Originator   string          `json:"originator"`
				ForkedFromID string          `json:"forked_from_id"`
			}
			if json.Unmarshal(rec.Payload, &meta) != nil {
				return nil, fmt.Errorf("invalid session metadata at line %d", line)
			}
			id := meta.SessionID
			if id == "" {
				id = meta.ID
			}
			if strings.TrimSpace(id) == "" || len(id) > 255 || (out.SessionID != "" && out.SessionID != id) {
				return nil, fmt.Errorf("missing or conflicting session ID at line %d", line)
			}
			if meta.ID != "" && meta.SessionID != "" && meta.ID != meta.SessionID {
				return nil, fmt.Errorf("conflicting session ID aliases at line %d", line)
			}
			out.SessionID, out.Version = id, meta.Version
			out.Source, out.Originator, out.ForkedFromID = meta.Source, meta.Originator, meta.ForkedFromID
			continue
		}
		if rec.Type != "response_item" && rec.Type != "event_msg" {
			out.Ignored++
			continue
		}
		var p struct {
			Type      string          `json:"type"`
			Role      string          `json:"role"`
			Content   json.RawMessage `json:"content"`
			Message   string          `json:"message"`
			Name      string          `json:"name"`
			Arguments string          `json:"arguments"`
			Input     string          `json:"input"`
			Output    json.RawMessage `json:"output"`
			CallID    string          `json:"call_id"`
		}
		if json.Unmarshal(rec.Payload, &p) != nil {
			return nil, fmt.Errorf("invalid payload at line %d", line)
		}
		role, text := p.Role, ""
		parts := []map[string]any{}
		if rec.Type == "event_msg" {
			switch p.Type {
			case "user_message":
				role = "user"
			case "agent_message":
				role = "assistant"
			default:
				out.Ignored++
				continue
			}
			text = p.Message
			parts = append(parts, map[string]any{"type": "text", "text": text})
		} else {
			switch p.Type {
			case "message":
				if role == "developer" {
					role = "system"
				}
				if role != "user" && role != "assistant" && role != "system" && role != "tool" {
					return nil, fmt.Errorf("unsupported role at line %d", line)
				}
				var blocks []map[string]any
				if json.Unmarshal(p.Content, &blocks) != nil {
					return nil, fmt.Errorf("invalid message content at line %d", line)
				}
				var texts []string
				for _, b := range blocks {
					typ, _ := b["type"].(string)
					if typ == "input_text" || typ == "output_text" || typ == "text" {
						value, ok := b["text"].(string)
						if !ok {
							return nil, fmt.Errorf("invalid text at line %d", line)
						}
						texts = append(texts, value)
						parts = append(parts, map[string]any{"type": "text", "text": value})
					} else {
						parts = append(parts, map[string]any{"type": "unsupported", "raw": b})
					}
				}
				text = strings.Join(texts, "\n")
			case "function_call", "custom_tool_call":
				role = "assistant"
				args := p.Arguments
				if p.Type == "custom_tool_call" {
					args = p.Input
				}
				parts = append(parts, map[string]any{"type": "tool_call", "id": p.CallID, "name": p.Name, "arguments": args})
				text = p.Name + "\n" + args
			case "function_call_output", "custom_tool_call_output":
				role = "tool"
				if json.Unmarshal(p.Output, &text) != nil {
					text = string(p.Output)
				}
				parts = append(parts, map[string]any{"type": "tool_result", "tool_call_id": p.CallID, "text": text})
			default:
				out.Ignored++
				continue
			}
		}
		ts, err := time.Parse(time.RFC3339Nano, rec.Timestamp)
		if err != nil {
			return nil, fmt.Errorf("invalid message timestamp at line %d", line)
		}
		content, _ := json.Marshal(parts)
		m := CodexArchiveMessage{Role: role, Content: content, Text: text, Timestamp: ts.UTC()}
		m.Hash = archiveHash([]byte(role + "\n" + string(content) + "\n" + rec.Timestamp))
		if rec.Type == "event_msg" {
			fallback = append(fallback, m)
		} else {
			out.Messages = append(out.Messages, m)
		}
		if len(out.Messages)+len(fallback) > maxCodexMessages {
			return nil, fmt.Errorf("too many messages (limit %d)", maxCodexMessages)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read JSONL: %w", err)
	}
	if out.SessionID == "" {
		return nil, fmt.Errorf("Codex session_meta is required")
	}
	if len(out.Messages) == 0 {
		out.Messages = fallback
	} else {
		out.Ignored += len(fallback)
	}
	if len(out.Messages) == 0 {
		return nil, fmt.Errorf("no supported conversation messages found")
	}
	return out, nil
}
