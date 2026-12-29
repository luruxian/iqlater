// 职责: 记录每个请求“做了什么”（首次出现的块按语义归并成事件），并生成有界的逐步时间线。
// 关联文件:
//   internal/server/biz/ri_facts.go
//   internal/server/biz/ri_facts_patterns.go
//   internal/server/biz/ri_attribution_engine.go
//   internal/server/biz/round_insight_classify.go
// 注意事项: 时间线只含类型、工具安全名、动作分类、文件序号或 basename 与校准后的 token，不含正文、命令、参数、路径、调用 ID。
//   不进入 GraphQL，只给服务端的模型解读使用。事件描述的是“本步新进入上下文的内容”，即上一步动作的结果。
//   失败标记优先使用协议字段；读文件和搜索结果内引用的退出码不代表读取或检索失败。

package biz

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/looplj/axonhub/internal/objects"
)

const (
	riTLMaxEvents = 8
	riTLMaxRows   = 400
	riTLMaxBytes  = 64 * 1024
)

const (
	riEvUser = iota + 1
	riEvAsst
	riEvInj
	riEvCall
	riEvRes
)

var riEvNames = [...]string{riEvUser: "user", riEvAsst: "asst", riEvInj: "inj", riEvCall: "call", riEvRes: "res"}

// riFactEv is one merged run of newly introduced blocks of the same meaning.
type riFactEv struct {
	kind      int
	tool, act string
	file      int // 1-based file ordinal, 0 for none
	bad       bool
	exit      int
	tok, n    int
}

func (a riFactEv) sameKey(b riFactEv) bool {
	return a.kind == b.kind && a.tool == b.tool && a.act == b.act && a.file == b.file && a.bad == b.bad && a.exit == b.exit
}

type riFactFail struct {
	tool, act string
	file      int
}

// riFactRF identifies a file within one round; a basename alone is not unique across rounds.
type riFactRF struct {
	round objects.GUID
	file  int
}

type riFactMod struct{ n, first, last int }

func (f *riFactsCollector) fileOrdinal(name string) int {
	if n, ok := f.fileOrd[name]; ok {
		return n
	}
	if len(f.fileName) >= riFactMaxBlocks {
		return 0
	}
	f.fileName = append(f.fileName, name)
	f.fileOrd[name] = len(f.fileName)
	return len(f.fileName)
}

func (f *riFactsCollector) fileTarget(ord int) string {
	if ord <= 0 || ord > len(f.fileName) {
		return ""
	}
	if f.inspect {
		if n := riSafeName(f.fileName[ord-1]); n != "" {
			return n
		}
	}
	return fmt.Sprintf("file-%d", ord)
}

// riFactAct keeps only the known action classes, never free text.
func riFactAct(a string) string {
	switch a {
	case "read", "write", "search", "exec", "load", "sleep", "compact":
		return a
	}
	return ""
}

func riFactTool(b *riBlock) string {
	if n := riFactName(b); n != "" {
		return n
	}
	return "tool"
}

// fileOf returns the ordinal of the file a read/write/search call or its result touched.
func (f *riFactsCollector) fileOf(b *riBlock) int {
	switch b.Action {
	case "read", "write", "search":
		if b.File != "" {
			return f.fileOrdinal(b.File)
		}
	}
	return 0
}

func (st *riFactStep) addEvent(ev riFactEv) {
	if n := len(st.events); n > 0 && st.events[n-1].sameKey(ev) {
		st.events[n-1].tok += ev.tok
		st.events[n-1].n += ev.n
		return
	}
	if len(st.events) >= riTLMaxEvents {
		st.evMore += ev.n
		st.evMoreTok += ev.tok
		return
	}
	st.events = append(st.events, ev)
}

// A file or search result may quote an arbitrary command's exit status.
// Only a tool error envelope or a short error reply is evidence in that case.
func riTimelineFailure(b *riBlock, tool string) (bool, int) {
	if b.resultFailed {
		return true, 0
	}
	if b.Text == "" {
		return false, 0
	}
	if b.Action == "read" || b.Action == "search" {
		return len(b.Text) < 400 && b.TextBytes < 400 && errorLeadPattern.MatchString(strings.TrimSpace(b.Text)), 0
	}
	a := analyzeToolResult(tool, &b.Text, false, true)
	if a.Outcome != RoundOutcomeFailure {
		return false, 0
	}
	if a.ExitCode != nil {
		return true, *a.ExitCode
	}
	return true, 0
}

// event maps one block that is new in this request to what it means, and keeps
// the per-step facts the pattern findings need.
func (f *riFactsCollector) event(st *riFactStep, b *riBlock, x *riContribution) {
	if !x.first {
		return
	}
	ev := riFactEv{n: 1, tok: x.tokens}
	cat := riAttributionCategory(b)
	switch {
	case x.call:
		ev.kind, ev.tool, ev.act, ev.file = riEvCall, riFactTool(b), riFactAct(b.Action), f.fileOf(b)
		switch ev.act {
		case "read", "search":
			st.explore = true
		case "write", "exec":
			st.busy = true
		}
		if ev.act == "write" && ev.file > 0 && f.cur >= 0 {
			key := riFactRF{x.round, ev.file}
			m := f.mods[key]
			if m == nil && len(f.mods) < riFactMaxBlocks {
				m = &riFactMod{first: x.step}
				f.mods[key] = m
			}
			if m != nil {
				m.n++
				m.last = x.step
			}
		}
	case cat == riCatSkills || b.Kind == "skill" || b.Action == "skill_attachment":
		ev.kind = riEvInj
	case x.result:
		ev.kind, ev.tool = riEvRes, riFactTool(b)
		if b.Kind == "tool_result" || b.Kind == "mcp_result" {
			ev.bad, ev.exit = riTimelineFailure(b, ev.tool)
			if ev.bad && len(st.fails) < riTLMaxEvents {
				st.fails = append(st.fails, riFactFail{tool: ev.tool, act: riFactAct(b.Action), file: f.fileOf(b)})
			}
		}
	case cat == riCatUser:
		ev.kind = riEvUser
	case cat == riCatAssistant:
		ev.kind = riEvAsst
	case cat == riCatInjected:
		ev.kind = riEvInj
	default:
		return
	}
	st.addEvent(ev)
}

type riTLEvent struct {
	T    string `json:"t"`
	Tool string `json:"tool,omitempty"`
	Act  string `json:"act,omitempty"`
	Tgt  string `json:"tgt,omitempty"`
	Tok  int    `json:"tok"`
	N    int    `json:"n,omitempty"`
	Bad  bool   `json:"bad,omitempty"`
	Exit int    `json:"exit,omitempty"`
}

type riTLRow struct {
	Seq  int         `json:"seq"`
	To   int         `json:"to,omitempty"`
	N    int         `json:"n,omitempty"` // merged steps; absent for a single step
	R    string      `json:"r"`
	S    int         `json:"s"`
	Se   int         `json:"se,omitempty"` // last in-round step of a merged row
	In   int         `json:"in"`
	Miss int         `json:"miss"`
	Out  int         `json:"out"`
	Ms   int         `json:"ms"`
	Ev   []riTLEvent `json:"ev"`
}

func (r *riTLRow) steps() int { return max(1, r.N) }

func (r *riTLRow) end() int { return max(r.Seq, r.To) }

type riTLDoc struct {
	V          int       `json:"v"`
	Scope      string    `json:"scope"`
	Steps      int       `json:"steps"`
	Compressed bool      `json:"compressed"`
	Truncated  bool      `json:"truncated,omitempty"`
	Rows       []riTLRow `json:"rows"`
}

// stepEvents renders one step's events; the eighth slot becomes a "more" summary
// when blocks were left over.
func (f *riFactsCollector) stepEvents(st *riFactStep) []riTLEvent {
	evs := st.events
	var more *riTLEvent
	if st.evMore > 0 && len(evs) > 0 {
		last := evs[len(evs)-1]
		evs = evs[:len(evs)-1]
		more = &riTLEvent{T: "more", Tok: last.tok + st.evMoreTok, N: last.n + st.evMore}
	}
	out := make([]riTLEvent, 0, len(evs)+1)
	for _, ev := range evs {
		e := riTLEvent{T: riEvNames[ev.kind], Tool: ev.tool, Act: ev.act, Tok: ev.tok, Bad: ev.bad, Exit: ev.exit}
		if ev.n > 1 {
			e.N = ev.n
		}
		if ev.file > 0 {
			e.Tgt = f.fileTarget(ev.file)
		}
		out = append(out, e)
	}
	if more != nil {
		out = append(out, *more)
	}
	return out
}

// tlRows builds one row per recorded request from scratch.
func (f *riFactsCollector) tlRows() []riTLRow {
	rows := make([]riTLRow, len(f.steps))
	for i := range f.steps {
		st := &f.steps[i]
		rows[i] = riTLRow{Seq: i + 1, R: riFactRoundID(st.round), S: st.step, In: st.input, Out: st.out, Ms: st.ms, Ev: f.stepEvents(st)}
		if st.measured {
			rows[i].Miss = st.input - st.cached
		}
	}
	return rows
}

// riTLShape describes a row's event sequence at the given looseness.
func riTLShape(r *riTLRow, level int) string {
	var sb strings.Builder
	for _, ev := range r.Ev {
		sb.WriteString(ev.T)
		if level <= 2 {
			sb.WriteByte('|')
			sb.WriteString(ev.Tool)
		}
		if level <= 1 && ev.Bad {
			sb.WriteString("|bad")
		}
		sb.WriteByte(';')
	}
	return sb.String()
}

// riTLMerge folds b, a later row with the same shape, into a. Totals add up and
// the input is the peak; a field that differs between the two is dropped.
func riTLMerge(a *riTLRow, b *riTLRow) {
	a.N = a.steps() + b.steps()
	a.To = b.end()
	a.Se = max(b.S, b.Se)
	a.In = max(a.In, b.In)
	a.Miss += b.Miss
	a.Out += b.Out
	a.Ms += b.Ms
	for i := range a.Ev {
		x, y := &a.Ev[i], &b.Ev[i]
		x.Tok += y.Tok
		x.N = max(1, x.N) + max(1, y.N)
		if x.Tool != y.Tool {
			x.Tool = ""
		}
		if x.Act != y.Act {
			x.Act = ""
		}
		if x.Tgt != y.Tgt {
			x.Tgt = ""
		}
		x.Bad = x.Bad || y.Bad
		if x.Exit != y.Exit {
			x.Exit = 0
		}
	}
}

func riTLCopy(r riTLRow) riTLRow {
	r.Ev = append([]riTLEvent(nil), r.Ev...)
	return r
}

// riTLMergeAdjacent merges neighbouring rows of one round whose event shape matches.
func riTLMergeAdjacent(base []riTLRow, level int) []riTLRow {
	var out []riTLRow
	shape := ""
	for i := range base {
		s := riTLShape(&base[i], level)
		if n := len(out); n > 0 && out[n-1].R == base[i].R && s == shape {
			riTLMerge(&out[n-1], &base[i])
			continue
		}
		out = append(out, riTLCopy(base[i]))
		shape = s
	}
	return out
}

// riTLBuckets is the last resort: fixed-size windows whose events are totalled by type.
func riTLBuckets(base []riTLRow, w int) []riTLRow {
	var out []riTLRow
	for from := 0; from < len(base); from += w {
		part := base[from:min(from+w, len(base))]
		row := riTLRow{Seq: part[0].Seq, R: part[0].R, S: part[0].S}
		var order []string
		sum := map[string]*riTLEvent{}
		for i := range part {
			p := &part[i]
			row.N += p.steps()
			row.To = p.end()
			if p.R != row.R {
				// A bucket spanning rounds has no meaningful local step range.
				// Keep only its global sequence and aggregate measurements.
				row.R, row.S, row.Se = "", 0, 0
			} else if row.R != "" {
				row.Se = max(p.S, p.Se)
			}
			row.In = max(row.In, p.In)
			row.Miss += p.Miss
			row.Out += p.Out
			row.Ms += p.Ms
			for _, ev := range p.Ev {
				a := sum[ev.T]
				if a == nil {
					a = &riTLEvent{T: ev.T}
					sum[ev.T] = a
					order = append(order, ev.T)
				}
				a.Tok += ev.Tok
				a.N += max(1, ev.N)
				a.Bad = a.Bad || ev.Bad
			}
		}
		row.Ev = make([]riTLEvent, 0, len(order))
		for _, t := range order {
			row.Ev = append(row.Ev, *sum[t])
		}
		out = append(out, row)
	}
	return out
}

// timeline renders the bounded per-step timeline of everything the engine has seen.
// It is recomputed from the collected state on every call.
func (e *riAttributionEngine) timeline(out *RoundAttribution) objects.JSONRawMessage {
	if out == nil || e.fx == nil || len(e.fx.steps) == 0 {
		return nil
	}
	f := e.fx
	doc := &riTLDoc{V: riFactsVersion, Scope: "round", Steps: len(f.steps), Truncated: out.Truncated || f.dropped}
	if f.session {
		doc.Scope = "session"
	}
	encode := func(rows []riTLRow, compressed bool) ([]byte, bool) {
		doc.Rows, doc.Compressed = rows, compressed
		raw, err := json.Marshal(doc)
		return raw, err == nil && len(raw) <= riTLMaxBytes
	}
	base := f.tlRows()
	if len(base) <= riTLMaxRows {
		if raw, ok := encode(base, false); ok {
			return raw
		}
	}
	for level := 1; level <= 3; level++ {
		if rows := riTLMergeAdjacent(base, level); len(rows) <= riTLMaxRows {
			if raw, ok := encode(rows, true); ok {
				return raw
			}
		}
	}
	for w := (len(base) + riTLMaxRows - 1) / riTLMaxRows; ; w *= 2 {
		rows := riTLBuckets(base, max(1, w))
		if raw, ok := encode(rows, true); ok || len(rows) == 1 {
			if !ok {
				return nil
			}
			return raw
		}
	}
}
