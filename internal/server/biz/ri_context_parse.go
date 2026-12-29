// 职责: 按输入顺序解析 Responses、Chat 与 Anthropic 协议中的上下文来源及调用关联。
// 关联文件:
//   internal/server/biz/ri_context_mcp.go
//   internal/server/biz/ri_context_parse_source.go
//   internal/server/biz/ri_estimate.go
//   internal/server/biz/ri_media.go
//   internal/server/biz/ri_fast_parse.go
// 注意事项: 正文、调用 ID、内容摘要和工具归因关联仅限后端使用，目录只返回类型和计量元数据。
//   无法计量或未进入 Text 的内容保留在 Raw，供有权限的块视图返回原文；Raw 不参与块 ID 与统计。

package biz

import (
	"path"
	"regexp"
	"strings"

	"github.com/tidwall/gjson"
)

type riBlock struct {
	Kind, Name                             string
	Text                                   string `json:"-"`
	Arguments                              string `json:"-"`
	CallID                                 string `json:"-"`
	Fingerprint                            string `json:"-"`
	Raw                                    string `json:"-"`
	tool                                   riToolOrigin
	resultFailed                           bool // explicit tool protocol flag, not inferred from returned content
	MediaType                              string
	Width, Height, DecodedBytes, TextBytes int
	TextEstimate                           int
	File, Action, Evidence, Format         string
	Bytes                                  int
	WallMs                                 *int
}

// A skill invocation uses Name for the loaded skill. Keep the invoking tool
// separate, and never treat an MCP endpoint or a file path as a service name.
type riToolOrigin struct {
	name, server, skill string
	mcp                 bool
}

var (
	riIdentifier      = regexp.MustCompile(`^[\p{Han}A-Za-z0-9_][\p{Han}A-Za-z0-9_.-]{0,62}$`)
	riSkillsTag       = regexp.MustCompile(`(?s)<available_skills(?:\s[^>]*)?>.*?</available_skills>|<skill_catalog(?:\s[^>]*)?>.*?</skill_catalog>|<skill_content(?:\s[^>]*)?>.*?</skill_content>|<skill_instructions(?:\s[^>]*)?>.*?</skill_instructions>|<skills_instructions(?:\s[^>]*)?>.*?</skills_instructions>|<skill>\s*<name>[^<>]+</name>\s*<path>[^<>]+</path>.*?</skill>`)
	riOpaqueContent   = regexp.MustCompile(`(?i)data:image/|<think(?:ing)?(?:>|\s)|"(?:encrypted_content|image_url|thinking|reasoning_content)"\s*:|"type"\s*:\s*"(?:image|input_image|thinking|reasoning|redacted_thinking)"`)
	riPrivateEnvelope = regexp.MustCompile(`(?i)"(?:authorization|authorization_token|headers)"\s*:`)
	riSkillName       = regexp.MustCompile(`\bname=["']([\p{Han}a-zA-Z0-9._-]{1,63})["']`)
)

func riSafeName(s string) string {
	if !riIdentifier.MatchString(s) {
		return ""
	}
	return strings.Clone(s)
}

func riVal(v gjson.Result, fields ...string) string {
	for _, key := range fields {
		if x := v.Get(key); x.Type != gjson.Null && x.String() != "" {
			return x.String()
		}
	}
	return ""
}

func riIsMCP(t, name string) bool {
	return t == "mcp" || strings.HasPrefix(t, "mcp_") || strings.HasPrefix(name, "mcp__") || strings.HasPrefix(name, "mcp.")
}

func riToolSource(name, server string, mcp bool) riToolOrigin {
	if !mcp {
		return riToolOrigin{name: riSafeName(name)}
	}
	for _, sep := range []string{"__", "."} {
		if tail, ok := strings.CutPrefix(name, "mcp"+sep); ok {
			embedded, local, found := strings.Cut(tail, sep)
			if !found || embedded == "" || (server != "" && embedded != server) {
				return riToolOrigin{mcp: true}
			}
			server, name = embedded, local
			break
		}
	}
	if strings.Contains(server, "__") {
		return riToolOrigin{mcp: true}
	}
	return riToolOrigin{name: riSafeName(name), server: riSafeName(server), mcp: true}
}

func (cache *riParseCache) callBlock(v gjson.Result) riBlock {
	name := riVal(v, "function.name", "name")
	var arg gjson.Result
	for _, key := range []string{"function.arguments", "arguments", "input", "action"} {
		if value := v.Get(key); value.Type != gjson.Null && value.String() != "" {
			arg = value
			break
		}
	}
	args := arg.String()
	if name == "" && v.Get("type").String() == "local_shell_call" {
		name = "shell"
	}
	b := riBlock{Kind: "tool_call", Name: riSafeName(name), Arguments: args, CallID: riVal(v, "call_id", "id"), Evidence: "tool_call", Bytes: len(v.Raw), Format: "json"}
	if !gjson.Valid(args) {
		b.Format = "code"
	}
	b.tool = riResolveTool(v, name, "", false)
	if !b.tool.mcp && name == "exec" && v.Get("type").Str == "custom_tool_call" {
		if inner := riCodexExec(args); inner != "" {
			b.Name = inner
			b.tool = riToolSource(inner, "", riIsMCP("", inner))
			b.Evidence = "codex_exec"
		}
	}
	if b.tool.mcp {
		b.Kind = "mcp_call"
		if b.Evidence != "codex_exec" {
			b.Evidence = "mcp_call"
		}
		if v.Get("namespace").Exists() || v.Get("function.namespace").Exists() {
			b.Name = b.tool.displayName(b.Name)
		}
	}
	cache.estimateCall(&b, name, arg)
	if b.Arguments == "" {
		b.Raw = v.Raw
	}
	a := gjson.Parse(args)
	switch strings.ToLower(b.tool.name) {
	case "read", "read_file", "readfile", "view_file", "filesystem.read_file", "read_text_file", "read_media_file":
		b.Action = "read"
	case "write", "write_file", "edit", "edit_file", "apply_patch", "filesystem.write_file":
		b.Action = "write"
	case "search", "grep", "glob", "find_files", "file_search":
		b.Action = "search"
	case "skill", "load_skill", "activate_skill":
		if b.tool.mcp {
			break
		}
		b.Action = "load"
		if n := riSafeName(riVal(a, "name", "skill")); n != "" {
			b.Name = n
			b.tool.skill = n
		}
		b.Evidence = "skill_call"
	case "exec", "exec_command", "shell", "bash", "pwsh", "powershell", "python", "cua_run_code":
		b.Action = "exec"
	case "sleep":
		b.Action = "sleep"
	case "compact", "compact_context":
		b.Action = "compact"
	}
	if b.Action == "read" || b.Action == "write" || b.Action == "search" {
		filename := strings.ReplaceAll(riVal(a, "file_path", "path", "file", "filename"), `\`, "/")
		if !strings.Contains(filename, "://") && !strings.HasSuffix(filename, "/") {
			b.File = riSafeName(path.Base(filename))
		}
	}
	return b
}

func (cache *riParseCache) resultBlock(v gjson.Result, calls map[string]riBlock) (riBlock, []riBlock) {
	id := riVal(v, "call_id", "tool_call_id", "tool_use_id", "id")
	c := calls[id]
	value := v.Get("output")
	if !value.Exists() {
		value = v.Get("content")
	}
	b := riBlock{Kind: "tool_result", Name: c.Name, CallID: id, Action: c.Action, File: c.File, Arguments: c.Arguments, Bytes: len(v.Raw), Evidence: "tool_result", Format: "text"}
	b.resultFailed = v.Get("is_error").Bool()
	var extra []riBlock
	hasMedia, dropped := cache.resultText(value, &b)
	if hasMedia {
		extra = cache.toolMedia(value)
	}
	if b.Name == "" {
		b.Name = riSafeName(riVal(v, "name"))
	}
	b.tool = c.tool
	if c.Kind == "" || v.Get("namespace").Exists() || v.Get("server_label").Exists() || v.Get("server_name").Exists() || !c.tool.mcp && riIsMCP(v.Get("type").Str, b.Name) {
		origin := riResolveTool(v, b.Name, "", false)
		switch {
		case c.tool.mcp && origin.mcp && c.tool.server != origin.server:
			b.tool, b.Name = riToolOrigin{mcp: true}, ""
		case c.Kind == "" || origin.mcp && !c.tool.mcp:
			b.tool = origin
		}
	}
	if b.tool.mcp {
		b.Kind = "mcp_result"
		b.Evidence = "mcp_result"
		if v.Get("namespace").Exists() || v.Get("function.namespace").Exists() {
			b.Name = b.tool.displayName(b.Name)
		}
	}
	// Attach after the media cache lookup: identical image data may belong to
	// different invocations. Do not retain call arguments on attachment blocks.
	for i := range extra {
		extra[i].tool, extra[i].CallID, extra[i].File = b.tool, id, b.File
	}
	if b.TextBytes > len(b.Text) {
		b.Fingerprint = riFingerprint(value.Raw)
	}
	// Arguments are copied from the call, so an empty or partial Text must not
	// hide the result itself: keep the result's original JSON for drill-down.
	switch {
	case b.Text == "" && b.Arguments == "":
		b.Raw = v.Raw
	case b.Text == "" || dropped:
		b.Raw = value.Raw
		if value.Type == gjson.String {
			b.Raw = value.Str
		}
	}
	if gjson.Valid(b.Text) {
		b.Format = "json"
	}
	if !b.tool.mcp && c.Evidence == "skill_call" && !b.resultFailed && b.Text != "" && !errorLeadPattern.MatchString(strings.TrimSpace(b.Text)) {
		b.Kind = "skill"
		b.Format = "markdown"
		b.Evidence = "skill_result"
	}
	if ms, ok := cache.wallTime(b.Text); ok && ms >= 0 && ms <= 2147483647 {
		b.WallMs = &ms
	}
	return b, extra
}

func parseRIContext(body []byte) []riBlock {
	return fastRIContext(body, nil)
}

func fastRIContext(body []byte, cache *riParseCache) (out []riBlock) {
	if !gjson.ValidBytes(body) {
		return nil
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return nil
	}
	// Many providers place the entire history first. A separate root.Get per
	// optional field rescans that history for each absent field. Keep only the
	// same first occurrence used by gjson.Get, and process it in protocol order.
	fields := make(map[string]gjson.Result, 8)
	root.ForEach(func(k, v gjson.Result) bool {
		switch k.Str {
		case "instructions", "system", "tools", "functions", "additional_tools", "mcp_servers", "messages", "input":
			if _, exists := fields[k.Str]; !exists {
				fields[k.Str] = v
			}
		}
		return true
	})
	calls := map[string]riBlock{}
	// Split a composite without counting its envelope or its text twice.
	finish := func(before, size int, raw string) {
		if len(out) == before {
			out = append(out, riBlock{Kind: "other", Bytes: size, Action: "unsupported", Evidence: "unknown_structure", Raw: raw})
			return
		}
		// Prefer assigning a message wrapper to the text block, keeping attachment
		// size stable when the client later appends more siblings.
		owner := before
		for i := before; i < len(out); i++ {
			size -= out[i].Bytes
			if out[owner].Fingerprint != "" && out[i].Fingerprint == "" {
				owner = i
			}
		}
		out[owner].Bytes += size
	}
	definitions := func(v gjson.Result, source string, parentServer string) {
		if !v.IsArray() {
			return
		}
		var tools riEstimateGroup
		mcp := source == "mcp_servers" || source == "mcp_list_tools"
		v.ForEach(func(_, def gjson.Result) bool {
			tool := riVal(def, "function.name", "name")
			name := tool
			if name == "" {
				name = riVal(def, "server_label", "type")
			}
			server := riVal(def, "server_label", "server_name")
			if parentServer != "" {
				server = parentServer
			}
			if source == "mcp_servers" {
				if server == "" {
					server = tool
				}
				tool = ""
			}
			b := riBlock{Kind: "tool_definition", Name: riSafeName(name), Evidence: "tool_schema", Format: "json", Bytes: len(def.Raw), Text: def.Raw}
			b.tool = riResolveTool(def, tool, server, mcp)
			if b.tool.mcp {
				b.Kind = "mcp_definition"
				b.Evidence = "mcp_schema"
				if def.Get("namespace").Exists() || def.Get("function.namespace").Exists() {
					b.Name = b.tool.displayName(b.Name)
				}
			}
			cache.estimateDefinition(&b, &tools, mcp || def.Get("server_url").Exists())
			if b.Text == "" {
				b.Raw = def.Raw
			}
			if def.Get("type").Str == "namespace" && (b.tool.mcp || tool == "functions" || tool == "clock") {
				out = appendToolNamespace(out, def.Get("tools"), b)
				return true
			}
			out = append(out, b)
			return true
		})
	}
	call := func(v gjson.Result) {
		b := cache.callBlock(v)
		if b.CallID != "" {
			calls[b.CallID] = b
		}
		out = append(out, b)
	}
	result := func(v gjson.Result, size int) {
		b, extra := cache.resultBlock(v, calls)
		b.Bytes = size
		for _, media := range extra {
			b.Bytes -= media.Bytes
		}
		if b.Bytes > 0 {
			out = append(out, b)
		}
		out = append(out, extra...)
	}
	content := func(v gjson.Result, role string, source gjson.Result) {
		origin := riOrigin(role, source)
		if origin.kind == "" || !v.Exists() || v.Type == gjson.Null {
			return
		}
		var system *riEstimateGroup
		if role == "system" {
			system = &riEstimateGroup{}
		}
		part := func(p gjson.Result) {
			if block, ok := cache.attachment(p); ok {
				out = append(out, origin.media(block))
				return
			}
			switch p.Get("type").String() {
			case "tool_use", "server_tool_use", "mcp_tool_use", "function_call", "custom_tool_call":
				call(p)
			case "tool_result", "mcp_tool_result", "function_call_output", "custom_tool_call_output", "code_execution_tool_result", "web_search_tool_result":
				result(p, len(p.Raw))
			case "text", "input_text", "output_text", "":
				text := p
				current := origin
				if p.IsObject() {
					text = p.Get("text")
					if src := p.Get("source"); src.IsObject() {
						if local := riOrigin(role, src); local.explicit {
							current = local
						}
					}
				}
				if text.Type != gjson.String {
					out = append(out, riMediaOrUnknown(p))
				} else {
					if current.kind == "user" && !current.explicit && riAgentMessage.MatchString(strings.TrimSpace(text.Str)) {
						// Harness agent relays can span multiple sibling blocks.
						origin = riMessageOrigin{kind: "inject", evidence: "agent_message"}
						current = origin
					}
					if role == "developer" && strings.HasPrefix(text.Str, "<tools>") {
						if parts := riDeferredMCP(text.Str, len(p.Raw)); len(parts) > 0 {
							out = append(out, parts...)
							return
						}
					}
					out = append(out, cache.messageBlocks(current, text.Str, len(p.Raw), system, v.IsArray())...)
				}
			default:
				out = append(out, riMediaOrUnknown(p))
			}
		}
		if v.IsArray() {
			v.ForEach(func(_, p gjson.Result) bool { part(p); return true })
		} else {
			part(v)
		}
	}
	for _, k := range []string{"instructions", "system"} {
		if v := fields[k]; v.Exists() && v.Type != gjson.Null {
			before := len(out)
			content(v, "system", gjson.Result{})
			finish(before, len(v.Raw), v.Raw)
		}
	}
	for _, k := range []string{"tools", "functions", "additional_tools", "mcp_servers"} {
		definitions(fields[k], k, "")
	}
	messages := fields["messages"]
	if !messages.IsArray() {
		messages = fields["input"]
	}
	if messages.Type == gjson.String {
		before := len(out)
		content(messages, "user", gjson.Result{})
		riAddRole(out[before:])
		return out
	}
	if !messages.IsArray() {
		return out
	}
	messages.ForEach(func(_, m gjson.Result) bool {
		before := len(out)
		role := m.Get("role").String()
		t := m.Get("type").String()
		switch t {
		case "additional_tools", "mcp_list_tools":
			definitions(m.Get("tools"), t, riVal(m, "server_label", "server_name"))
		case "compaction", "compaction_summary", "context_summary":
			b := riBlock{Kind: "summary", Name: "compact", Evidence: t, Action: "compact", Bytes: len(m.Raw), Format: "text"}
			if _, dropped := cache.resultText(m.Get("content"), &b); b.Text == "" || dropped {
				b.Raw = m.Raw
			}
			out = append(out, b)
		case "mcp_call":
			call(m)
			if m.Get("output").Exists() {
				out[len(out)-1].Bytes -= len(m.Get("output").Raw)
				result(m, len(m.Get("output").Raw))
			}
		case "function_call", "custom_tool_call", "local_shell_call", "tool_use", "mcp_tool_use":
			call(m)
		case "function_call_output", "custom_tool_call_output", "local_shell_call_output", "tool_result", "mcp_tool_result":
			result(m, len(m.Raw))
		case "message", "":
			if m.Get("channel").String() == "analysis" || role == "reasoning" || role == "thinking" || m.Get("thought").Bool() {
				out = append(out, riOpaqueBlock(m, "hidden_reasoning"))
				break
			}
			if role == "tool" || role == "function" {
				result(m, len(m.Raw))
			} else {
				source := m.Get("source")
				for _, key := range []string{"reasoning_content", "reasoning", "thinking", "encrypted_content", "audio"} {
					if part := m.Get(key); part.Exists() && part.Type != gjson.Null {
						if key == "audio" {
							out = append(out, riOrigin(role, source).media(riMakeMedia(part, "audio")))
						} else {
							out = append(out, riOpaqueBlock(part, "hidden_reasoning"))
						}
					}
				}
				content(m.Get("content"), role, source)
				if tc := m.Get("tool_calls"); tc.IsArray() {
					tc.ForEach(func(_, v gjson.Result) bool { call(v); return true })
				}
				if f := m.Get("function_call"); f.IsObject() {
					call(f)
				}
				if before == len(out) {
					out = append(out, riMediaOrUnknown(m))
				}
			}
		default:
			if b, ok := cache.attachment(m); ok {
				out = append(out, riOrigin(role, m.Get("source")).media(b))
			} else {
				out = append(out, riMediaOrUnknown(m))
			}
		}
		finish(before, len(m.Raw), m.Raw)
		if t != "additional_tools" && t != "mcp_list_tools" && role != "system" {
			riAddRole(out[before:])
		}
		return true
	})
	return out
}
