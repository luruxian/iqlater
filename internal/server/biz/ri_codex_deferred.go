// 职责: 从 Codex 开发者消息的按需加载清单中分离 MCP 服务声明，不将声明视作调用或完整工具定义。
// 关联文件:
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/ri_attribution_engine.go
//   internal/server/biz/ri_estimate.go

package biz

import "strings"

func riDeferredMCP(text string, size int) []riBlock {
	if len(text) > 64<<10 || !strings.HasSuffix(strings.TrimSpace(text), "</tools>") {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	if len(lines) < 4 || len(lines) > 512 || strings.TrimSpace(lines[0]) != "<tools>" || strings.TrimSpace(lines[1]) != "Deferred tool namespaces:" {
		return nil
	}
	var parts []riBlock
	var group riEstimateGroup
	add := func(s, server string) {
		if s == "" {
			return
		}
		b := riBlock{Kind: "inject", Text: s, Bytes: len(s), TextBytes: len(s), Evidence: "developer_message", Format: "text"}
		if server != "" {
			b.Kind, b.Name, b.Evidence = "mcp_definition", server, "mcp_deferred"
			b.tool = riToolOrigin{mcp: true, server: server}
		}
		b.TextEstimate = group.add(riUTF16Length(s), riBlockTokens, 0)
		parts = append(parts, b)
	}
	start, pos := 0, 0
	for _, line := range lines {
		if tail, ok := strings.CutPrefix(strings.TrimSpace(line), "- mcp__"); ok {
			name, _, _ := strings.Cut(tail, ": ")
			if server := riSafeName(name); server != "" && !strings.Contains(server, "__") {
				add(text[start:pos], "")
				add(line, server)
				start = pos + len(line)
			}
		}
		pos += len(line)
	}
	if len(parts) == 0 {
		return nil
	}
	add(text[start:], "")
	parts[0].Bytes += size - len(text)
	return parts
}
