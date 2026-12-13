// 职责: 自动识别 Codex/Claude Code JSONL，保留 Claude 消息分支而不执行工具。
// 关联文件:
//
//	internal/server/biz/codex_session_parser.go
//	internal/server/biz/codex_session_import.go
//
// 注意事项: Claude 归档保留所有消息分支；不是客户端恢复时的当前分支投影。子代理使用独立身份。
package biz

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

func ParseSessionArchive(data []byte) (*CodexArchive, error) {
	if len(data) == 0 || len(data) > MaxCodexImportBytes || !utf8.Valid(data) || bytes.Contains(data, []byte{0}) {
		return nil, fmt.Errorf("JSONL must be UTF-8, nonempty, without NUL and at most 16 MiB")
	}
	scanner := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	scanner.Buffer(make([]byte, 4096), MaxCodexImportBytes)
	for scanner.Scan() {
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		var first struct {
			Type      string `json:"type"`
			SessionID string `json:"sessionId"`
			UUID      string `json:"uuid"`
		}
		if json.Unmarshal(scanner.Bytes(), &first) != nil {
			return nil, fmt.Errorf("invalid JSONL record")
		}
		if first.Type == "session_meta" || first.Type == "response_item" || first.Type == "event_msg" {
			a, e := ParseCodexArchive(data)
			if a != nil {
				a.Provider = "codex"
			}
			return a, e
		}
		if first.SessionID != "" || first.UUID != "" || first.Type == "file-history-snapshot" || first.Type == "queue-operation" || first.Type == "summary" {
			return ParseClaudeArchive(data)
		}
	}
	return nil, fmt.Errorf("unrecognized conversation archive format")
}

type claudeArchiveRecord struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionId"`
	UUID      string `json:"uuid"`
	Parent    string `json:"parentUuid"`
	Timestamp string `json:"timestamp"`
	Version   string `json:"version"`
	Sidechain bool   `json:"isSidechain"`
	AgentID   string `json:"agentId"`
	Message   struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

func ParseClaudeArchive(data []byte) (*CodexArchive, error) {
	if len(data) == 0 || len(data) > MaxCodexImportBytes || !utf8.Valid(data) || bytes.Contains(data, []byte{0}) {
		return nil, fmt.Errorf("invalid Claude JSONL size or encoding")
	}
	out := &CodexArchive{Provider: "claude_code", Originator: "Claude Code", Source: json.RawMessage(`"unknown"`)}
	scanner := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	scanner.Buffer(make([]byte, 4096), MaxCodexImportBytes)
	seen := map[string]string{}
	links := map[string]string{}
	mainMessages := false
	agent := ""
	side := false
	line := 0
	for scanner.Scan() {
		line++
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		var r claudeArchiveRecord
		if json.Unmarshal(scanner.Bytes(), &r) != nil || r.Type == "" {
			return nil, fmt.Errorf("invalid Claude record at line %d", line)
		}
		if r.SessionID != "" {
			if strings.TrimSpace(r.SessionID) == "" || len(r.SessionID) > 255 || (out.SessionID != "" && out.SessionID != r.SessionID) {
				return nil, fmt.Errorf("conflicting Claude session ID at line %d", line)
			}
			out.SessionID = r.SessionID
		}
		if r.UUID != "" {
			if previous, exists := links[r.UUID]; exists && previous != r.Parent {
				return nil, fmt.Errorf("conflicting Claude parent link")
			}
			links[r.UUID] = r.Parent
		}
		if r.Type != "user" && r.Type != "assistant" {
			out.Ignored++
			continue
		}
		if r.UUID == "" || len(r.UUID) > 255 || r.SessionID == "" || r.Message.Role != r.Type {
			return nil, fmt.Errorf("missing Claude message identity or invalid role at line %d", line)
		}
		if r.Sidechain {
			side = true
		} else {
			mainMessages = true
		}
		if r.AgentID != "" {
			if agent != "" && agent != r.AgentID {
				return nil, fmt.Errorf("multiple Claude agents in one file")
			}
			agent = r.AgentID
		}
		if r.Version != "" {
			out.Version = r.Version
		}
		ts, e := time.Parse(time.RFC3339Nano, r.Timestamp)
		if e != nil {
			return nil, fmt.Errorf("invalid Claude timestamp at line %d", line)
		}
		var text string
		var blocks []map[string]any
		if json.Unmarshal(r.Message.Content, &text) == nil {
			blocks = []map[string]any{{"type": "text", "text": text}}
		} else {
			if json.Unmarshal(r.Message.Content, &blocks) != nil || blocks == nil {
				return nil, fmt.Errorf("invalid Claude content at line %d", line)
			}
			texts := []string{}
			for _, b := range blocks {
				switch b["type"] {
				case "text":
					value, ok := b["text"].(string)
					if !ok {
						return nil, fmt.Errorf("invalid Claude text at line %d", line)
					}
					texts = append(texts, value)
				case "tool_use", "tool_result":
					encoded, _ := json.Marshal(b)
					texts = append(texts, string(encoded))
				}
			}
			text = strings.Join(texts, "\n")
		}
		// Original record is retained, including isMeta, compaction flags and tool payloads.
		content, _ := json.Marshal(map[string]any{"blocks": blocks, "claude_record": json.RawMessage(scanner.Bytes())})
		var original map[string]any
		decoder := json.NewDecoder(bytes.NewReader(scanner.Bytes()))
		decoder.UseNumber()
		_ = decoder.Decode(&original)
		canonical, _ := json.Marshal(original)
		hash := archiveHash(canonical)
		if r.Type == "user" {
			if original["isMeta"] == true || original["isCompactSummary"] == true {
				text = ""
			} else {
				var display []string
				for _, b := range blocks {
					if b["type"] == "text" {
						if v, ok := b["text"].(string); ok {
							display = append(display, v)
						}
					}
				}
				text = strings.Join(display, "\n")
			}
		}
		if old, ok := seen[r.UUID]; ok {
			if old != hash {
				return nil, fmt.Errorf("conflicting duplicate Claude UUID at line %d", line)
			}
			out.Ignored++
			continue
		}
		seen[r.UUID] = hash
		out.Messages = append(out.Messages, CodexArchiveMessage{SourceID: r.UUID, ParentSourceID: r.Parent, ExplicitParent: true, Role: r.Type, Content: content, Text: text, Timestamp: ts.UTC(), Hash: archiveHash([]byte("claude-import:" + hash))})
		if len(out.Messages) > maxCodexMessages {
			return nil, fmt.Errorf("too many Claude messages")
		}
	}
	if e := scanner.Err(); e != nil {
		return nil, e
	}
	if out.SessionID == "" || len(out.Messages) == 0 {
		return nil, fmt.Errorf("Claude sessionId and conversation messages required")
	}
	// Preserve file order but reject forward/cyclic message parents; unknown parents can be metadata or omitted history.
	positions := map[string]int{}
	for i, m := range out.Messages {
		positions[m.SourceID] = i
	}
	for i := range out.Messages {
		m := &out.Messages[i]
		visited := map[string]bool{m.SourceID: true}
		parent := m.ParentSourceID
		for parent != "" {
			if visited[parent] {
				return nil, fmt.Errorf("cyclic Claude parent link")
			}
			visited[parent] = true
			if _, ok := positions[parent]; ok {
				break
			}
			next, ok := links[parent]
			if !ok {
				break
			}
			parent = next
		}
		m.ParentSourceID = parent
		if p, ok := positions[m.ParentSourceID]; ok && p >= i {
			return nil, fmt.Errorf("forward or cyclic Claude parent link")
		}
	}
	if side {
		if mainMessages {
			return nil, fmt.Errorf("mixed main and sidechain messages require separate files")
		}
		if agent == "" {
			return nil, fmt.Errorf("Claude sidechain requires agentId to avoid merging with its main session")
		}
		out.SessionID += "/agent/" + agent
		out.Source = json.RawMessage(`"subagent"`)
	}
	return out, nil
}
