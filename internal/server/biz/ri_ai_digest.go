// 职责: 把归因结果与确定性 facts 压缩成发给平台模型的紧凑 JSON 摘要，按固定顺序收缩以适配输入预算。
// 关联文件:
//   internal/server/biz/ri_attribution_types.go
//   internal/server/biz/ri_facts.go
//   internal/server/biz/ri_ai_advisor.go
//   internal/server/biz/ri_ai_client.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
// 注意事项:
//   摘要只含统计与安全名称。SendNames=false 时工具、MCP、Skill、文件名一律换成 tool-1 这类匿名序号，映射只在本次渲染内有效，
//   证据靠 roundID/step/position 定位，所以不需要还原。
//   收缩顺序固定，每级只收缩一件事：1 去文件名 2 timeline 缩到 200 行 3 各维度行 20 4 行 10 5 timeline 缩到 80 行 6 rounds 8
//   7 bigBlocks/breaks 5 8 去掉 timeline 9 只剩 category/detail 与 findings；timeline 是逐步文本行（不是 facts 里的 JSON rows），超限时保留疑似失败、用户消息和高用量行，其余合并成 "... x n steps"；
//   Trimmed 只在收缩真正改变了内容时才为真。token 估算沿用 riTokens(riUTF16Length)。

package biz

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
)

var (
	errRIAIFactsInvalid = errors.New("facts are not valid")
	errRIAIDigestTooBig = errors.New("digest exceeds the input budget")
)

// riAIFinding is one deterministic finding, the only thing a model item may cite.
type riAIFinding struct {
	ID             string
	Order          int // investigation priority in the original findings array
	Kind           string
	RoundID        string
	Step           int
	Position       int
	Label          string
	FromStep       int
	ToStep         int
	Count          int
	PeakTokens     int
	ObservedTokens int
}

type riAIDigest struct {
	Text     string
	Tokens   int
	Trimmed  bool
	Findings map[string]riAIFinding
}

const (
	riAIDigestLevels      = 10
	riAIDigestWrapperCost = 40
)

var (
	// One thing shrinks per level: 1 file names, 2 timeline to 200 lines, 3 rows 20, 4 rows 10, 5 timeline to 80,
	// 6 rounds 8, 7 breaks/bigBlocks 5, 8 no timeline, 9 only category/detail rows and findings.
	riAIRowLimits      = [riAIDigestLevels]int{40, 40, 40, 20, 10, 10, 10, 10, 10, 10}
	riAIRoundLimits    = [riAIDigestLevels]int{15, 15, 15, 15, 15, 15, 8, 8, 8, 0}
	riAIBlockLimits    = [riAIDigestLevels]int{10, 10, 10, 10, 10, 10, 10, 5, 5, 0}
	riAITimelineLimits = [riAIDigestLevels]int{-1, -1, 200, 200, 200, 80, 80, 80, 0, 0}
)

// Keys under which facts carry a tool, MCP, skill or file name.
var riAINameKeys = map[string]bool{"label": true, "name": true, "tool": true, "server": true, "skill": true, "mcp": true, "file": true}

// Keys that only exist for file names or paths.
var riAIFileKeys = []string{"file", "files", "path", "paths", "filename", "filenames"}

// riAIClean removes control and format characters, collapses whitespace and truncates to max runes.
func riAIClean(s string, max int) string {
	var b strings.Builder

	space := false

	for _, r := range s {
		switch {
		case unicode.IsSpace(r) || unicode.IsControl(r):
			space = b.Len() > 0
		case unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029':
		default:
			if space {
				b.WriteByte(' ')
				space = false
			}

			b.WriteRune(r)
		}
	}

	out := b.String()
	if max > 0 {
		if r := []rune(out); len(r) > max {
			out = strings.TrimSpace(string(r[:max]))
		}
	}

	return out
}

type riAIAnon struct {
	names  map[string]string
	counts map[string]int
}

func newRIAIAnon() *riAIAnon {
	return &riAIAnon{names: map[string]string{}, counts: map[string]int{}}
}

func (a *riAIAnon) name(prefix, s string) string {
	if s == "" {
		return ""
	}

	if strings.HasPrefix(s, "mcp__") || strings.HasPrefix(s, "mcp.") {
		prefix = "mcp"
	}

	if v, ok := a.names[s]; ok {
		return v
	}

	a.counts[prefix]++
	v := fmt.Sprintf("%s-%d", prefix, a.counts[prefix])
	a.names[s] = v

	return v
}

func riAIKnownCategory(s string) bool {
	return slices.Contains(riCategories[:], s)
}

func riAIPrefixForKey(key string) string {
	switch key {
	case "skill":
		return "skill"
	case "file":
		return "file"
	case "server", "mcp":
		return "mcp"
	default:
		return "tool"
	}
}

// riAIScrub walks decoded facts, drops file-only keys when dropFiles is set and rewrites every string.
func riAIScrub(v any, key string, dropFiles bool, f func(key, s string) string) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))

		for k, val := range x {
			// Older facts also carry estimates on blocks, rounds and the cache aggregate.
			switch k {
			case "impactTokens", "impactKind", "share", "severity", "cacheReadWeight", "equivalent", "cachedCostShare", "hitRate":
				continue
			}

			if dropFiles && slices.Contains(riAIFileKeys, k) {
				continue
			}

			out[k] = riAIScrub(val, k, dropFiles, f)
		}

		// A file-kind entry keeps its position but loses the file name.
		if kind, _ := x["kind"].(string); dropFiles && riAIFileKind(kind) {
			for _, k := range []string{"name", "label"} {
				if _, ok := out[k]; ok {
					out[k] = ""
				}
			}
		}

		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = riAIScrub(val, key, dropFiles, f)
		}

		return out
	case string:
		return f(key, x)
	default:
		return v
	}
}

func riAIString(m map[string]any, key string) string {
	switch x := m[key].(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	}

	return ""
}

func riAIInt(m map[string]any, key string) int {
	if n, ok := m[key].(json.Number); ok {
		if i, err := n.Int64(); err == nil {
			return int(i)
		}

		if f, err := n.Float64(); err == nil {
			return int(f)
		}
	}

	return 0
}

func riAIFindings(facts map[string]any) map[string]riAIFinding {
	out := map[string]riAIFinding{}

	list, _ := facts["findings"].([]any)
	for i, raw := range list {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}

		id := riAIClean(riAIString(m, "id"), 80)
		if id == "" {
			continue
		}

		if _, dup := out[id]; dup {
			continue
		}

		out[id] = riAIFinding{
			ID:             id,
			Order:          i,
			Kind:           riAIClean(riAIString(m, "kind"), 60),
			RoundID:        riAIClean(riAIString(m, "roundID"), 80),
			Step:           riAIInt(m, "step"),
			Position:       riAIInt(m, "position"),
			Label:          riAIClean(riAIString(m, "label"), 80),
			FromStep:       max(riAIInt(m, "fromStep"), 0),
			ToStep:         max(riAIInt(m, "toStep"), 0),
			Count:          max(riAIInt(m, "count"), 0),
			PeakTokens:     max(riAIInt(m, "peakTokens"), 0),
			ObservedTokens: max(riAIInt(m, "observedTokens"), 0),
		}
	}

	return out
}

func riAILimit(v any, n int) any {
	if list, ok := v.([]any); ok && len(list) > n {
		return list[:n]
	}

	return v
}

// riAIBuildDigest renders the smallest-loss digest that fits budget tokens.
func riAIBuildDigest(att *RoundAttribution, sendNames bool, budget int) (*riAIDigest, error) {
	if att == nil || len(att.Facts) == 0 {
		return nil, errRIAIFactsInvalid
	}

	var facts map[string]any

	dec := json.NewDecoder(bytes.NewReader(att.Facts))
	dec.UseNumber()

	if err := dec.Decode(&facts); err != nil || facts == nil {
		return nil, errRIAIFactsInvalid
	}

	findings := riAIFindings(facts)

	var first string

	for level := range riAIDigestLevels {
		text := riAIRenderDigest(att, facts, sendNames, level)
		if level == 0 {
			first = text
		}

		tokens := riTokens(riUTF16Length(text)) + riAIDigestWrapperCost
		if tokens <= budget {
			return &riAIDigest{Text: text, Tokens: tokens, Trimmed: text != first, Findings: findings}, nil
		}
	}

	return nil, errRIAIDigestTooBig
}

func riAIRenderDigest(att *RoundAttribution, facts map[string]any, sendNames bool, level int) string {
	anon := newRIAIAnon()
	showFiles := level == 0 && sendNames && att.CanInspect
	rowLimit := riAIRowLimits[level]
	core := level >= riAIDigestLevels-1

	dims := []string{"category", "detail"}
	if !core {
		dims = []string{"tool", "mcp", "skill", "category", "detail"}
		if showFiles {
			dims = append(dims, "file")
		}
	}

	rows := map[string][]any{}

	for _, d := range dims {
		for _, r := range att.Rows {
			if r == nil || r.Dimension != d || len(rows[d]) >= rowLimit {
				continue
			}

			name := ""

			switch d {
			case "category", "detail":
			default:
				name = riAIClean(riSafeName(r.Name), 80)
				if d == "file" && name == "" {
					continue
				}

				if !sendNames {
					name = anon.name(d, name)
				}
			}

			row := map[string]any{"kind": riAIClean(r.Kind, 60)}
			if name != "" {
				row["name"] = name
			}

			for k, v := range map[string]int{
				"first": r.First, "repeated": r.Repeated, "raw": r.Raw, "definitions": r.Definitions, "arguments": r.Arguments,
				"results": r.Results, "calls": r.Calls, "occurrences": r.Occurrences, "tools": r.Tools,
			} {
				if v != 0 {
					row[k] = v
				}
			}

			if r.Unused {
				row["unused"] = true
			}

			rows[d] = append(rows[d], row)
		}
	}

	// Register every row name before facts so a label that repeats a row name maps to the same token.
	if !sendNames {
		for _, r := range att.Rows {
			if r != nil && (r.Dimension == "tool" || r.Dimension == "mcp" || r.Dimension == "skill" || r.Dimension == "file") {
				anon.name(r.Dimension, riAIClean(riSafeName(r.Name), 80))
			}
		}
	}

	scrub := func(key, s string) string {
		s = riAIClean(s, 80)
		if !riAINameKeys[key] || s == "" || riAIKnownCategory(s) {
			return s
		}

		if sendNames {
			return s
		}

		return anon.name(riAIPrefixForKey(key), s)
	}

	dropFiles := level >= 1 || !sendNames || !att.CanInspect
	clean := func(key string) any {
		v, ok := facts[key]
		if !ok {
			return nil
		}

		return riAIScrub(v, key, dropFiles, scrub)
	}

	out := map[string]any{
		"scope":        riAIClean(riAIString(facts, "scope"), 20),
		"requests":     att.Total,
		"rounds":       att.Rounds,
		"input":        att.Input,
		"cached":       att.Cached,
		"output":       att.Output,
		"coveredInput": att.CoveredInput,
		"first":        att.First,
		"repeated":     att.Repeated,
		"truncated":    att.Truncated,
		"findings":     clean("findings"),
		"dimensions":   rows,
	}

	// Keep the cache token counts at every level; only the list of breaks shrinks.
	if cache, ok := clean("cache").(map[string]any); ok {
		if breaks, ok := cache["breaks"]; ok {
			if core {
				delete(cache, "breaks")
			} else {
				cache["breaks"] = riAILimit(breaks, riAIBlockLimits[level])
			}
		}

		out["cache"] = cache
	}

	if limit := riAITimelineLimits[level]; !core && limit != 0 {
		if lines := riAIRenderTimeline(att.Timeline, limit, sendNames, showFiles, anon); len(lines) > 0 {
			out["timeline"] = lines
		}
	}

	if !core {
		if v := clean("growth"); v != nil {
			out["growth"] = v
		}

		if v := clean("bigBlocks"); v != nil {
			out["bigBlocks"] = riAILimit(v, riAIBlockLimits[level])
		}

		if v := clean("rounds"); v != nil {
			out["roundDetails"] = riAILimit(v, riAIRoundLimits[level])
		}
	}

	return riAIJSON(out)
}

// riAIFileKind reports finding or block kinds that carry a file name in their label.
func riAIFileKind(kind string) bool {
	k := strings.ToLower(kind)

	return strings.Contains(k, "file") || strings.Contains(k, "churn")
}

// riAITokK abbreviates a token count: 120, 1.2k, 38k, 1.2M.
func riAITokK(n int) string {
	switch {
	case n < 1000:
		return fmt.Sprint(n)
	case n < 10_000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	case n < 1_000_000:
		return fmt.Sprintf("%dk", (n+500)/1000)
	case n < 10_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	default:
		return fmt.Sprintf("%dM", (n+500_000)/1_000_000)
	}
}

func riAIDuration(ms int) string {
	switch {
	case ms <= 0:
		return ""
	case ms < 1000:
		return fmt.Sprintf("%dms", ms)
	case ms < 10_000:
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	default:
		return fmt.Sprintf("%ds", (ms+500)/1000)
	}
}

var riAIGenericFile = regexp.MustCompile(`^file-\d+$`)

// riAITimelineScore keeps suspected failures and user messages first, then large or slow steps.
func riAITimelineScore(r *riTLRow) float64 {
	score := float64(r.Miss) + float64(r.Ms)/10

	for _, ev := range r.Ev {
		score += float64(ev.Tok)

		if ev.Bad {
			score += 1e12
		}

		if ev.T == "user" {
			score += 1e9
		}
	}

	return score
}

// riAITimelineRows keeps at most limit lines: the first and last row, then the highest scoring rows, with
// every gap of dropped rows shown as one "... x n steps" line.
func riAITimelineRows(rows []riTLRow, limit int) (keep []bool, gaps int) {
	keep = make([]bool, len(rows))
	if limit < 0 || len(rows) <= limit {
		for i := range keep {
			keep[i] = true
		}

		return keep, 0
	}

	order := make([]int, len(rows))
	for i := range order {
		order[i] = i
	}

	sort.SliceStable(order, func(a, b int) bool { return riAITimelineScore(&rows[order[a]]) > riAITimelineScore(&rows[order[b]]) })

	for want := limit; want > 0; want-- {
		for i := range keep {
			keep[i] = false
		}

		keep[0], keep[len(rows)-1] = true, true

		kept := 2
		for _, i := range order {
			if kept >= want {
				break
			}

			if !keep[i] {
				keep[i] = true
				kept++
			}
		}

		gaps = 0

		for i := range keep {
			if !keep[i] && (i == 0 || keep[i-1]) {
				gaps++
			}
		}

		if kept+gaps <= limit {
			return keep, gaps
		}
	}

	return keep, gaps
}

// riAIRenderTimeline turns the facts timeline into compact text lines, one per step, in step order.
func riAIRenderTimeline(raw []byte, limit int, sendNames, showFiles bool, anon *riAIAnon) []string {
	if len(raw) == 0 {
		return nil
	}

	var doc riTLDoc
	if json.Unmarshal(raw, &doc) != nil || len(doc.Rows) == 0 {
		return nil
	}

	name := func(prefix, s string) string {
		s = riAIClean(s, 80)
		if s == "" || !sendNames {
			return anon.name(prefix, s)
		}

		return s
	}

	target := func(s string) string {
		s = riAIClean(s, 80)
		switch {
		case s == "":
			return ""
		case !sendNames:
			return anon.name("file", s)
		case riAIGenericFile.MatchString(s) || showFiles:
			return s
		default:
			return "file"
		}
	}

	keep, _ := riAITimelineRows(doc.Rows, limit)
	lines := make([]string, 0, len(doc.Rows)+4)
	rounds := map[string]int{}
	lastRound, gap := "", 0

	flushGap := func() {
		if gap > 0 {
			lines = append(lines, fmt.Sprintf("... x %d steps", gap))
			gap = 0
		}
	}

	for i := range doc.Rows {
		r := &doc.Rows[i]
		if !keep[i] {
			gap += r.steps()

			continue
		}

		flushGap()

		mixed := r.R == "" && r.steps() > 1
		if mixed {
			lines = append(lines, "-- mixed rounds; no local step numbers --")
			lastRound = ""
		} else if r.R != lastRound {
			n, ok := rounds[r.R]
			if !ok {
				n = len(rounds) + 1
				rounds[r.R] = n
			}

			lines = append(lines, fmt.Sprintf("-- round %d %s --", n, riAIClean(r.R, 80)))
			lastRound = r.R
		}

		var b strings.Builder

		if mixed {
			fmt.Fprintf(&b, "x%d in<=%s", r.steps(), riAITokK(r.In))
		} else if r.steps() > 1 {
			fmt.Fprintf(&b, "#%d-%d x%d in<=%s", r.S, max(r.Se, r.S), r.steps(), riAITokK(r.In))
		} else {
			fmt.Fprintf(&b, "#%d in=%s", r.S, riAITokK(r.In))
		}

		fmt.Fprintf(&b, " miss=%s out=%s", riAITokK(r.Miss), riAITokK(r.Out))

		if d := riAIDuration(r.Ms); d != "" {
			b.WriteString(" " + d)
		}

		for _, ev := range r.Ev {
			b.WriteString(" | " + riAIClean(ev.T, 8))

			if ev.Tool != "" {
				b.WriteString(" " + name("tool", ev.Tool))
			}

			if ev.Act != "" && ev.Act != ev.Tool {
				b.WriteString(" " + riAIClean(ev.Act, 12))
			}

			if t := target(ev.Tgt); t != "" {
				b.WriteString(" " + t)
			}

			b.WriteString(" " + riAITokK(ev.Tok))

			if ev.N > 1 {
				fmt.Fprintf(&b, " x%d", ev.N)
			}

			if ev.Bad {
				b.WriteString(" bad")
			}

			if ev.Exit != 0 {
				fmt.Fprintf(&b, " exit=%d", ev.Exit)
			}
		}

		lines = append(lines, b.String())
	}

	flushGap()

	return lines
}
