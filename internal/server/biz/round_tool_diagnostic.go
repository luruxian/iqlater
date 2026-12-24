// 职责: 分类工具错误，并返回工具参数与输出的原文及失败摘要。
// 关联文件:
//   internal/server/biz/round_insight_classify.go
//   internal/server/biz/round_insight_types.go
//   internal/server/biz/round_tool_diagnostic_test.go
//   internal/server/biz/ri_context.go
// 注意事项: 分类只用于已判定失败的工具，不能据此判断工具成败；Description、Command 与 Output 各最多 1 MiB，超出时截断。

package biz

import (
	"encoding/json"
	"regexp"
	"strings"
)

// ErrorExcerpt renders fixed labels rather than the text following an error marker.
var diagnosticReasons = []struct {
	category string
	label    string
	pattern  *regexp.Regexp
}{
	{"test_failed", "Test failed", regexp.MustCompile(`(?i)--- fail:|assertion(error| failed)|assert\s+failed|error:\s*not equal|tests? failed|failed tests?|test failure|测试失败|断言失败`)},
	{"permission", "Permission denied", regexp.MustCompile(`(?i)permission denied|access (is )?denied|not permitted|unauthorized|forbidden|eacces|eperm|权限不足|拒绝访问|无权访问`)},
	{"command_missing", "Command not found", regexp.MustCompile(`(?i)command not found|not recognized as|commandnotfoundexception|executable file not found|(?:sh|bash): (?:line \d+: )?[\w.-]+: not found|无法将.+识别为|不是内部或外部命令|找不到命令`)},
	{"dependency", "Missing dependency", regexp.MustCompile(`(?i)cannot find (?:module|package|crate)|module not found|modulenotfounderror|no module named|could not resolve (?:dependency|dependencies)|unresolved import|missing dependency|no required module provides|依赖缺失|找不到模块`)},
	{"timeout", "Operation timed out", regexp.MustCompile(`(?i)timed?\s*out|deadline exceeded|etimedout|超时`)},
	{"network", "Network error", regexp.MustCompile(`(?i)connection (?:refused|reset|aborted|closed)|econn(?:refused|reset)|network is unreachable|no such host|could not resolve host|enotfound|dns lookup|failed to connect|网络连接失败|连接被拒绝|无法连接`)},
	{"not_found", "File or directory not found", regexp.MustCompile(`(?i)no such file|file not found|filenotfound|directorynotfound|pathnotfound|does not exist|cannot find (?:the )?(?:file|path)|enoent|找不到路径|找不到文件|系统找不到指定|文件不存在`)},
	{"compile", "Compilation failed", regexp.MustCompile(`(?i)compilation (?:failed|error)|compile error|build failed|syntax\s*error|error (?:ts|cs|c|e)\d{3,5}|undefined:|cannot use .+ as |could not compile|编译失败|语法错误`)},
	{"invalid_argument", "Invalid argument", regexp.MustCompile(`(?i)invalid (?:argument|option|parameter|flag)|unknown (?:flag|option|argument)|unrecognized (?:argument|option)|parameterbindingexception|flag provided but not defined|参数错误|无效参数`)},
}

const diagnosticScanBytes = 64 << 10

func diagnosticWindow(text string) string {
	if len(text) <= diagnosticScanBytes {
		return text
	}
	return text[:diagnosticScanBytes/2] + "\n" + text[len(text)-diagnosticScanBytes/2:]
}

func toolFailureCategory(text string) string {
	window := diagnosticWindow(text)
	for _, reason := range diagnosticReasons {
		if reason.pattern.MatchString(window) {
			return reason.category
		}
	}
	return "other"
}

var (
	diagnosticState = regexp.MustCompile(`(?i)^(expected|actual)\s*:\s*['"]?(failed|canceled|cancelled|completed|running|pending|processing|recovered|partial|success|failure|true|false|null|nil)['"]?$`)
	diagnosticExit  = regexp.MustCompile(`(?i)^\[?exit[ _]code\s*[:=]\s*(-?[0-9]{1,3})\]?$`)
	diagnosticTest  = regexp.MustCompile(`^--- FAIL:\s*(Test[A-Z][A-Za-z_]{1,56}(?:/[a-z_]{1,48})?)\s*(?:\(\d+(?:\.\d+)?s\))?$`)
)

const diagnosticOutputLimit = 1 << 20

func toolDiagnostic(arguments *string, output string, failed bool) *RoundToolDiagnostic {
	d := &RoundToolDiagnostic{}
	keep := func(s string) *string {
		v, cut := riTruncate(s, diagnosticOutputLimit)
		d.Truncated = d.Truncated || cut
		return &v
	}
	if arguments != nil && *arguments != "" {
		var args struct {
			Description string `json:"description"`
			Command     string `json:"command"`
			Cmd         string `json:"cmd"`
		}
		if json.Unmarshal([]byte(*arguments), &args) != nil {
			d.Command = keep(*arguments)
		} else {
			if desc := strings.TrimSpace(args.Description); desc != "" {
				d.Description = keep(desc)
			}
			cmd := strings.TrimSpace(args.Command)
			if cmd == "" {
				cmd = strings.TrimSpace(args.Cmd)
			}
			if cmd == "" {
				// Non-shell tools: show the full arguments rather than nothing.
				cmd = *arguments
			}
			d.Command = keep(cmd)
		}
	}
	if output != "" {
		d.Output = keep(output)
	}
	if !failed {
		return d
	}
	var errors []string
	seen := map[string]bool{}
	add := func(line string) {
		if seen[line] || len(errors) >= 12 {
			return
		}
		seen[line] = true
		errors = append(errors, line)
	}
	window := diagnosticWindow(output)
	for _, reason := range diagnosticReasons {
		if reason.pattern.MatchString(window) {
			add(reason.label)
			break
		}
	}
	for raw := range strings.SplitSeq(window, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case diagnosticExit.MatchString(line):
			add("Exit code: " + diagnosticExit.FindStringSubmatch(line)[1])
		case diagnosticState.MatchString(line):
			m := diagnosticState.FindStringSubmatch(line)
			add(strings.ToLower(m[1]) + `: "` + m[2] + `"`)
		case strings.EqualFold(strings.Join(strings.Fields(line), " "), "Error: Not equal:"):
			add("Error: Not equal")
		case diagnosticTest.MatchString(line):
			add("FAIL: " + diagnosticTest.FindStringSubmatch(line)[1])
		}
	}
	if len(errors) > 0 {
		excerpt := strings.Join(errors, "\n")
		d.ErrorExcerpt = &excerpt
	}
	return d
}
