// 职责: 轮次诊断的纯函数：把上游错误归类、清理错误文本，并从工具结果文本里判断成败、退出码和客户端自报的耗时。
// 关联文件:
//   internal/server/biz/round_insight.go
//   internal/server/biz/round_insight_types.go
//   internal/server/biz/trace.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   工具成败只在有明确证据时标 certain（错误标志、退出码）；只靠文本规则判断的失败标 inferred；其余一律 unknown，不计入失败率。
//   文本规则只对“执行类”工具生效，read_file、grep 等工具的结果里出现 error 字样不能当作失败。
//   本文件不保存、不返回工具结果正文，只返回长度、退出码和耗时。
//   错误文本进入接口前必须去掉密钥并截断。

package biz

import (
	"regexp"
	"strconv"
	"strings"
)

const roundFailureMessageMax = 200

var (
	secretTokenPattern = regexp.MustCompile(`(?i)(sk|mk|ah)-[A-Za-z0-9_\-]{6,}`)
	bearerPattern      = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9_\-.=]{8,}`)
	spacePattern       = regexp.MustCompile(`\s+`)
)

// sanitizeRoundMessage masks secrets, collapses whitespace and truncates an upstream error text.
func sanitizeRoundMessage(msg string) string {
	msg = secretTokenPattern.ReplaceAllString(msg, "$1-***")
	msg = bearerPattern.ReplaceAllString(msg, "${1}***")
	msg = strings.TrimSpace(spacePattern.ReplaceAllString(msg, " "))

	runes := []rune(msg)
	if len(runes) > roundFailureMessageMax {
		return string(runes[:roundFailureMessageMax]) + "…"
	}

	return msg
}

// classifyExecutionFailure maps one non-completed upstream execution to a layer and class.
// status is the execution status (failed or canceled), code the upstream HTTP status when known.
func classifyExecutionFailure(status string, code *int, message string) (layer, class string) {
	lower := strings.ToLower(message)

	if strings.Contains(lower, "stream ended without terminal event") ||
		strings.Contains(lower, "content_filter") ||
		strings.Contains(lower, "incomplete") && !strings.Contains(lower, "context canceled") {
		return RoundLayerOutput, RoundClassIncomplete
	}

	if status == "canceled" || strings.Contains(lower, "context canceled") {
		return RoundLayerUpstream, RoundClassCanceled
	}

	c := 0
	if code != nil {
		c = *code
	}

	switch {
	case c == 401 || c == 403 || strings.Contains(lower, "api key") && strings.Contains(lower, "disabled"):
		return RoundLayerUpstream, RoundClassAuth
	case c == 429 || strings.Contains(lower, "rate limit") || strings.Contains(lower, "quota"):
		return RoundLayerUpstream, RoundClassRateLimit
	case c == 408 || c == 504 || strings.Contains(lower, "timeout") || strings.Contains(lower, "timed out") ||
		strings.Contains(lower, "deadline exceeded"):
		return RoundLayerUpstream, RoundClassTimeout
	case c >= 500 || strings.Contains(lower, "temporarily unavailable") || strings.Contains(lower, "no available accounts") ||
		strings.Contains(lower, "service unavailable") || strings.Contains(lower, "bad gateway") || strings.Contains(lower, "overloaded"):
		return RoundLayerUpstream, RoundClassUnavailable
	case strings.Contains(lower, "max_tokens") || strings.Contains(lower, "context length") ||
		strings.Contains(lower, "context_length") || strings.Contains(lower, "maximum context") ||
		strings.Contains(lower, "too many tokens") || strings.Contains(lower, "prompt is too long"):
		return RoundLayerUpstream, RoundClassContextLength
	case c >= 400 && c < 500:
		return RoundLayerUpstream, RoundClassInvalidRequest
	default:
		return RoundLayerUpstream, RoundClassOther
	}
}

// toolResultAnalysis is what the gateway can tell about one tool result without keeping its text.
type toolResultAnalysis struct {
	Outcome      string
	Confidence   string
	ExitCode     *int
	WallTimeMs   *int
	FailureClass string
	ResultChars  int
}

var (
	exitCodePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bexit(?:ed)?(?:\s+with)?\s+(?:code|status)[:\s=]+(-?\d+)`),
		regexp.MustCompile(`(?i)"exit_?code"\s*:\s*(-?\d+)`),
		regexp.MustCompile(`(?i)\bexit_?code\s*=\s*(-?\d+)`),
		regexp.MustCompile(`(?i)\bprocess exited with code\s+(-?\d+)`),
		regexp.MustCompile(`(?i)\[exit\s+(-?\d+)\]`),
	}
	pwshExitFooter = regexp.MustCompile(`(?i)(?:^|\n)\[exit code: -?\d+\]$`)
	wallTimePattern = regexp.MustCompile(`(?i)wall[ _]time[:\s]+([0-9]+(?:\.[0-9]+)?)\s*(ms|milliseconds?|s|secs?|seconds?)?`)
	// wallTimeJSONPattern reads the time of the command itself from a JSON result, e.g. Codex's "wall_time_seconds":0.04.
	wallTimeJSONPattern = regexp.MustCompile(`(?i)"wall_time_seconds"\s*:\s*([0-9]+(?:\.[0-9]+)?)`)
	// execToolPattern marks tools whose output is the output of a program, where error text is meaningful.
	execToolPattern = regexp.MustCompile(`(?i)(bash|shell|exec|command|terminal|powershell|pwsh|cmd|python|^js$|run)`)
	errorTextRules  = []*regexp.Regexp{
		regexp.MustCompile(`(?i)command not found`),
		regexp.MustCompile(`(?i)no such file or directory`),
		regexp.MustCompile(`(?i)permission denied`),
		regexp.MustCompile(`(?i)traceback \(most recent call last\)`),
		regexp.MustCompile(`(?i)\bsyntaxerror\b`),
		regexp.MustCompile(`(?m)^\s*(fatal|error)\s*[:：]`),
		regexp.MustCompile(`命令执行失败|执行失败`),
		// Codex: a script that completed but whose inner exec_command call failed reports it in its JSON body.
		regexp.MustCompile(`(?i)exec_command failed`),
	}
	errorLeadPattern = regexp.MustCompile(`(?i)^\s*(error|failed|exception)\b`)
)

// scanLimit bounds how much of a tool result is searched, so huge outputs stay cheap.
const scanLimit = 4096

// analyzeToolResult judges one tool result. hasResult is false when the next request never carried one.
func analyzeToolResult(name string, text *string, isError, hasResult bool) toolResultAnalysis {
	res := toolResultAnalysis{Outcome: RoundOutcomeUnknown, Confidence: RoundConfidenceNone}
	if !hasResult {
		return res
	}

	var body string
	if text != nil {
		body = *text
		res.ResultChars = len([]rune(body))
	}

	head := body
	if len(head) > scanLimit {
		head = head[:scanLimit]
	}

	if ms, ok := parseWallTimeMs(head); ok {
		res.WallTimeMs = &ms
	}

	if isError {
		res.Outcome, res.Confidence, res.FailureClass = RoundOutcomeFailure, RoundConfidenceCertain, RoundClassErrorFlag
		return res
	}

	trimmed := strings.TrimSpace(head)
	lowerTrim := strings.ToLower(trimmed)

	if strings.HasPrefix(lowerTrim, "status: running") || strings.HasPrefix(lowerTrim, "started background job") {
		res.Outcome, res.Confidence = RoundOutcomeRunning, RoundConfidenceCertain
		return res
	}

	// Some clients state the verdict themselves. Codex starts a failed script's result with "Script failed", for example
	// when its sandbox rejected the command, and there is no exit code in that case.
	if strings.HasPrefix(lowerTrim, "script failed") {
		res.Outcome, res.Confidence, res.FailureClass = RoundOutcomeFailure, RoundConfidenceCertain, RoundClassErrorFlag
		return res
	}

	// A long PowerShell log may quote other commands' exit codes. Prefer the
	// harness footer, which is outside the scanned prefix for large results.
	exitText := head
	if strings.EqualFold(name, "pwsh") {
		if footer := pwshExitFooter.FindString(strings.TrimSpace(body[max(0, len(body)-128):])); footer != "" {
			exitText = footer
		}
	}
	if code, ok := parseExitCode(exitText); ok {
		res.ExitCode = &code

		res.Confidence = RoundConfidenceCertain
		if code == 0 {
			res.Outcome = RoundOutcomeSuccess
		} else {
			res.Outcome, res.FailureClass = RoundOutcomeFailure, RoundClassExitCode
		}

		return res
	}

	if trimmed == "" {
		return res
	}

	if errorLeadPattern.MatchString(trimmed) && len(trimmed) < 400 {
		res.Outcome, res.Confidence, res.FailureClass = RoundOutcomeFailure, RoundConfidenceInferred, RoundClassErrorText
		return res
	}

	if execToolPattern.MatchString(name) {
		for _, rule := range errorTextRules {
			if rule.MatchString(head) {
				res.Outcome, res.Confidence, res.FailureClass = RoundOutcomeFailure, RoundConfidenceInferred, RoundClassErrorText
				return res
			}
		}
	}

	return res
}

// parseExitCode returns the first exit code found in text.
func parseExitCode(text string) (int, bool) {
	for _, p := range exitCodePatterns {
		if m := p.FindStringSubmatch(text); m != nil {
			if code, err := strconv.Atoi(m[1]); err == nil {
				return code, true
			}
		}
	}

	return 0, false
}

// parseWallTimeMs reads a "Wall time: 4.45 seconds" style duration reported by the client. The whole-call figure wins
// over the JSON figure of the command inside it, because the whole call is what the person waited for.
func parseWallTimeMs(text string) (int, bool) {
	m := wallTimePattern.FindStringSubmatch(text)
	if m == nil {
		if j := wallTimeJSONPattern.FindStringSubmatch(text); j != nil {
			if v, err := strconv.ParseFloat(j[1], 64); err == nil && v >= 0 {
				return int(v * 1000), true
			}
		}

		return 0, false
	}

	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil || v < 0 {
		return 0, false
	}

	switch strings.ToLower(m[2]) {
	case "ms", "millisecond", "milliseconds":
		return int(v), true
	default:
		return int(v * 1000), true
	}
}
