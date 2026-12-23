// 职责: 分类工具错误，并只从工具参数和结果中投影可安全展示的诊断信息。
// 关联文件:
//   internal/server/biz/round_insight_classify.go
//   internal/server/biz/round_insight_types.go
//   internal/server/biz/round_tool_diagnostic_test.go
// 注意事项: 不透传未知日志、源码或命令参数；分类只用于已判定失败的工具，不能据此判断工具成败。

package biz

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Render fixed labels rather than arbitrary text following an error marker. Tool
// output can be anything, including full source files or multiline credentials.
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
	// Any indication of credential material disables free-form display. Even a
	// seemingly benign next line may be the value of the previous field.
	diagnosticPrivate     = regexp.MustCompile(`(?i)password|passwd|passphrase|pwd\b|auth(?:orization)?\b|bearer|cookie|secret|token|credential|private[ _-]?key|api[ _-]?key|access[ _-]?key|connection[ _-]?string|ssh(?:-|\s)|(?:^|\s)-[A-Za-z]|\.pem\b|\.env\b|BEGIN [A-Z ]+ KEY|://|\b(?:sk|mk|ah|ghp|github_pat|xox[baprs])[-_]|\bAKIA|\beyJ|@|账号|帐号|账户|口令|密码|密钥|秘钥|凭据|验证码|令牌|授权码`)
	diagnosticDescription = regexp.MustCompile(`^[\p{Han}A-Za-z 、，。()（）-]{2,80}$`)
	diagnosticAction      = regexp.MustCompile(`(?i)^(?:检查|核查|核对|测试|读取|运行|验证|查看|查询|执行|查找|构建|编译|部署|更新|修复|分析|生成|处理|复核|定位|统计|搜索|安装|对比|确认|check |test |read |run |verify |inspect |build |list |search |update |review |compile |validate )`)
	diagnosticOpaque      = regexp.MustCompile(`[a-zA-Z]{16,}`)
	// A command preview never includes positional data, filters or flags with values.
	diagnosticCommand = regexp.MustCompile(`^(?:go (?:test|build|vet|fmt)|(?:pnpm|npm|yarn) (?:run (?:build|test|lint)|test|build)|node --test|python3? -m pytest|pytest|cargo (?:test|check|build)|git (?:status|diff|log)|ls|pwd|Get-ChildItem)(?: (?:\./\.\.\.|-v|-q|--noEmit|--short|--stat))*$`)
	diagnosticState   = regexp.MustCompile(`(?i)^(expected|actual)\s*:\s*['"]?(failed|canceled|cancelled|completed|running|pending|processing|recovered|partial|success|failure|true|false|null|nil)['"]?$`)
	diagnosticExit    = regexp.MustCompile(`(?i)^\[?exit[ _]code\s*[:=]\s*(-?[0-9]{1,3})\]?$`)
	diagnosticTest    = regexp.MustCompile(`^--- FAIL:\s*(Test[A-Z][A-Za-z_]{1,56}(?:/[a-z_]{1,48})?)\s*(?:\(\d+(?:\.\d+)?s\))?$`)
)

func sanitizedToolDiagnostic(arguments *string, output string, failed bool) *RoundToolDiagnostic {
	d := &RoundToolDiagnostic{}
	if arguments != nil && *arguments != "" {
		var args struct {
			Description string `json:"description"`
			Command     string `json:"command"`
			Cmd         string `json:"cmd"`
		}
		if len(*arguments) > diagnosticScanBytes || json.Unmarshal([]byte(*arguments), &args) != nil {
			d.Truncated = true
		} else {
			desc := strings.TrimSpace(args.Description)
			if desc != "" {
				if diagnosticDescription.MatchString(desc) && diagnosticAction.MatchString(desc) && !diagnosticPrivate.MatchString(desc) && !diagnosticOpaque.MatchString(desc) {
					d.Description = &desc
				} else {
					d.Truncated = true
				}
			}
			cmd := strings.TrimSpace(args.Command)
			if cmd == "" {
				cmd = strings.TrimSpace(args.Cmd)
			}
			if cmd != "" {
				if len(cmd) <= 160 && diagnosticCommand.MatchString(cmd) {
					d.Command = &cmd
				} else {
					d.Truncated = true
				}
			}
		}
	}
	window := diagnosticWindow(output)
	if len(output) > diagnosticScanBytes {
		d.Truncated = true
	}
	var lines, errors []string
	seen := map[string]bool{}
	add := func(line string, isError bool) {
		if seen[line] {
			return
		}
		if len(lines) >= 12 {
			d.Truncated = true
			return
		}
		seen[line] = true
		lines = append(lines, line)
		if isError {
			errors = append(errors, line)
		}
	}
	if failed {
		for _, reason := range diagnosticReasons {
			if reason.pattern.MatchString(window) {
				add(reason.label, true)
				break
			}
		}
	}
	private := diagnosticPrivate.MatchString(window)
	if private {
		d.Truncated = true
	}
	for raw := range strings.SplitSeq(window, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		switch {
		case diagnosticExit.MatchString(line):
			add("Exit code: "+diagnosticExit.FindStringSubmatch(line)[1], failed)
		case failed && diagnosticState.MatchString(line):
			m := diagnosticState.FindStringSubmatch(line)
			add(strings.ToLower(m[1])+`: "`+m[2]+`"`, true)
		case failed && strings.EqualFold(strings.Join(strings.Fields(line), " "), "Error: Not equal:"):
			add("Error: Not equal", true)
		case !private && failed && diagnosticTest.MatchString(line):
			add("FAIL: "+diagnosticTest.FindStringSubmatch(line)[1], true)
			d.Truncated = true
		case !private && !failed && (line == "PASS" || line == "OK"):
			add(line, false)
		default:
			d.Truncated = true
		}
	}
	if len(errors) > 0 {
		excerpt := strings.Join(errors, "\n")
		d.ErrorExcerpt = &excerpt
	}
	if len(lines) > 0 {
		safe := strings.Join(lines, "\n")
		d.Output = &safe
	}
	return d
}
