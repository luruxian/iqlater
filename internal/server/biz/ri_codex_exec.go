// 职责: 静态识别 Codex exec 包装中的单次工具调用、退出码和 MCP 结构化返回状态。
// 关联文件:
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/round_insight_classify.go
//   internal/server/biz/ri_codex_exec_test.go
// 注意事项: 只接受完整匹配的窄语法，不执行脚本、不猜测动态工具名或把普通数字输出当作退出码。

package biz

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

var (
	riExecStart = regexp.MustCompile(`^\s*(?:(?:const|let|var)\s+([A-Za-z_]\w*)\s*=\s*|(text)\s*\(\s*)?await\s+tools\s*\.\s*([A-Za-z_]\w*)\s*\(\s*`)
	riExecPrint = regexp.MustCompile(`^text\s*\(\s*([A-Za-z_]\w*)\s*(?:\.\s*(output|exit_code|content))?\s*\)\s*;?$`)
	riExecJSON  = regexp.MustCompile(`^text\s*\(\s*JSON\.stringify\s*\(\s*([A-Za-z_]\w*)\s*\)\s*\)\s*;?$`)
	// Codex's MCP printer iterates content only after the unconditional call.
	riExecContent = regexp.MustCompile(`^for\s*\(\s*const\s+([A-Za-z_]\w*)\s+of\s+([A-Za-z_]\w*)\.content\s*\?\?\s*\[\s*\]\s*\)\s*if\s*\(\s*([A-Za-z_]\w*)\.type\s*===\s*(?:"text"|'text')\s*\)\s*text\s*\(\s*([A-Za-z_]\w*)\.text\s*\)\s*;?$`)
	riExecExit    = regexp.MustCompile(`^Script completed\r?\nWall time [0-9]+(?:\.[0-9]+)? seconds\r?\nOutput:\r?\n(?:\r?\n)*[ \t]*(-?[0-9]+)\s*$`)
	riExecHeader  = regexp.MustCompile(`^Script completed\r?\nWall time [0-9]+(?:\.[0-9]+)? seconds\r?\nOutput:\r?\n`)
	riExecKey     = regexp.MustCompile(`^[A-Za-z_]\w*`)
	riExecScalar  = regexp.MustCompile(`^(?:true|false|null|-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)`)
)

func riCodexExec(code string) string {
	name, _, _ := riExecWrapper(code)
	return name
}

// Only inspect a complete MCP result envelope. Text printed from a content
// fragment is untrusted tool output, even if it looks like a status field.
func riCodexMCPOutcome(code, output string, result *toolResultAnalysis) {
	if result.FailureClass == RoundClassErrorFlag || len(output) > 1<<20 {
		return
	}
	header := riExecHeader.FindString(output)
	if header == "" {
		return
	}
	result.Outcome, result.Confidence, result.FailureClass, result.ExitCode = RoundOutcomeUnknown, RoundConfidenceNone, "", nil
	_, _, full := riExecWrapper(code)
	if !full {
		return
	}
	body := strings.TrimSpace(output[len(header):])
	if !gjson.Valid(body) {
		return
	}
	obj := gjson.Parse(body)
	flag := obj.Get("isError")
	if !obj.Get("content").IsArray() || (flag.Type != gjson.True && flag.Type != gjson.False) {
		return
	}
	result.Outcome, result.Confidence = RoundOutcomeSuccess, RoundConfidenceCertain
	if flag.Bool() {
		result.Outcome, result.FailureClass = RoundOutcomeFailure, RoundClassErrorFlag
	}
}

func riCodexExitCode(code, output string) (int, bool) {
	if len(output) > 512 {
		return 0, false
	}
	m := riExecExit.FindStringSubmatch(output)
	if m == nil {
		return 0, false
	}
	if name, printsExit, _ := riExecWrapper(code); name != "exec_command" || !printsExit {
		return 0, false
	}
	n, err := strconv.ParseInt(m[1], 10, 32)
	if err != nil {
		return 0, false
	}
	return int(n), true
}

func riExecWrapper(code string) (name string, printsExit, fullResult bool) {
	if len(code) > 64<<10 {
		return "", false, false
	}
	m := riExecStart.FindStringSubmatch(code)
	if m == nil {
		return "", false, false
	}
	bound, wrapped, name := m[1], m[2] != "", riSafeName(m[3])
	if name == "" || name == "constructor" || name == "__proto__" || !riExecBinding(bound) {
		return "", false, false
	}
	if strings.HasPrefix(name, "mcp__") {
		origin := riToolSource(name, "", true)
		if origin.server == "" || origin.name == "" {
			return "", false, false
		}
	}
	p := riExecInput(code[len(m[0]):])
	if strings.HasPrefix(string(p), "{") && !p.literal(0) {
		return "", false, false
	}
	if !p.take(')') || wrapped && !p.take(')') {
		return "", false, false
	}
	tail := strings.TrimLeft(string(p), " \t\r\n")
	separator := p[:len(p)-len(tail)]
	rest := strings.TrimRight(tail, " \t\r\n")
	if rest == "" || rest == ";" {
		return name, false, wrapped
	}
	if bound == "" || rest[0] != ';' && !strings.ContainsAny(string(separator), "\r\n") {
		return "", false, false
	}
	rest = strings.TrimLeft(strings.TrimPrefix(rest, ";"), " \t\r\n")
	if print := riExecPrint.FindStringSubmatch(rest); print != nil && print[1] == bound {
		return name, print[2] == "exit_code", print[2] == ""
	}
	if print := riExecJSON.FindStringSubmatch(rest); print != nil && print[1] == bound && bound != "JSON" {
		return name, false, true
	}
	if loop := riExecContent.FindStringSubmatch(rest); loop != nil && loop[2] == bound && riExecBinding(loop[1]) && loop[1] != bound && loop[1] == loop[3] && loop[1] == loop[4] {
		return name, false, false
	}
	return "", false, false
}

func riExecBinding(s string) bool {
	// Exclude shadowed helpers and names which cannot bind a result in strict JS.
	switch s {
	case "tools", "text", "eval", "arguments", "await", "break", "case", "catch", "class", "const", "continue", "debugger",
		"default", "delete", "do", "else", "enum", "export", "extends", "false", "finally", "for", "function", "if", "implements",
		"import", "in", "instanceof", "interface", "let", "new", "null", "package", "private", "protected", "public", "return",
		"static", "super", "switch", "this", "throw", "true", "try", "typeof", "var", "void", "while", "with", "yield":
		return false
	}
	return true
}

// Only data literals can occur inside the argument. No spread, computed keys,
// comments, nested invocations or template substitutions are evaluated or skipped.
type riExecInput string

func (p *riExecInput) take(c byte) bool {
	s := strings.TrimLeft(string(*p), " \t\r\n")
	*p = riExecInput(s)
	if len(s) == 0 || s[0] != c {
		return false
	}
	*p = (*p)[1:]
	return true
}

func (p *riExecInput) literal(depth int) bool {
	if depth > 32 {
		return false
	}
	end := byte('}')
	if p.take('[') {
		end = ']'
	} else if !p.take('{') {
		if p.quoted() {
			return true
		}
		v := riExecScalar.FindString(string(*p))
		*p = (*p)[len(v):]
		return v != ""
	}
	for !p.take(end) {
		if end == '}' {
			key := riExecKey.FindString(string(*p))
			if key != "" {
				*p = (*p)[len(key):]
			} else if len(*p) == 0 || (*p)[0] == '`' || !p.quoted() {
				return false
			}
			if !p.take(':') {
				return false
			}
		}
		if !p.literal(depth + 1) {
			return false
		}
		if !p.take(',') {
			return p.take(end)
		}
	}
	return true
}

func (p *riExecInput) quoted() bool {
	s := string(*p)
	if len(s) == 0 || !strings.ContainsRune("\"'`", rune(s[0])) {
		return false
	}
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case s[0]:
			*p = (*p)[i+1:]
			return true
		case '\\':
			i++
		case '$':
			if s[0] == '`' && strings.HasPrefix(s[i:], "${") {
				return false
			}
		case '\r', '\n':
			if s[0] != '`' {
				return false
			}
		}
	}
	return false
}
