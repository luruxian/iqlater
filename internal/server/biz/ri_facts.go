// 职责: 汇总缓存、输入变化、内容块与行为证据，供轮次和会话诊断使用。
// 关联文件:
//   internal/server/biz/ri_attribution_engine.go
//   internal/server/biz/ri_attribution.go
//   internal/server/biz/ri_attribution_types.go
// 注意事项: 输出只含统计、位置和安全名称，不含正文、参数、调用 ID；文件名仅在有查看权限时出现，否则为匿名序号。
//   不同线索可以指向相同输入，只提供可核对的观测值，不能作为成本分摊或节省额。
//   内容块的未命中量按缓存前缀估算。输入构成来自归因引擎的互斥分类，不从线索反推。

package biz

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/looplj/axonhub/internal/objects"
)

const (
	riFactsVersion      = 1
	riFactsMaxBytes     = 48 * 1024
	riFactBreakMinMiss  = 5000            // uncached input must exceed this to be a cache break
	riFactBreakRatioDiv = 5               // ... and exceed 1/5 (20%) of the previous step's input
	riFactIdleGap       = 5 * time.Minute // start-to-start gap that explains a cold cache
	riFactMinBlock      = 64              // smaller blocks are not worth aggregating
	riFactMaxBlocks     = 20000
	riFactMaxSteps      = roundInsightMaxCalls
	riFactMaxBreaks     = 20
	riFactMaxBigBlocks  = 15
	riFactMaxSeries     = 64
	riFactMaxEvents     = 10
	riFactMaxRepeats    = 20
	riFactMaxRounds     = 30
	riFactMaxFindings   = 30
	riFactGrowthWindow  = 8
	riFactMinShare      = 0.01   // filter small blocks and tool results by calibrated input volume
	riFactUnusedShare   = 0.02   // unused definitions below 2% of covered input are noise
	riFactContextSteps  = 20     // context_size needs a long enough task ...
	riFactContextPeak   = 100000 // ... and a large enough context
)

// riFactStep is one request in processing order.
type riFactStep struct {
	round                  objects.GUID
	step                   int
	start                  time.Time
	model                  string
	measured               bool
	input, cached          int
	newMiss                int
	repeatMiss             int
	bigTokens, bigPosition int
	boundaryPosition       int
	// What the step did, for the timeline and the pattern findings (see ri_facts_timeline.go).
	out, ms       int
	events        []riFactEv
	evMore        int // raw blocks beyond riTLMaxEvents merged events
	evMoreTok     int
	fails         []riFactFail
	explore, busy bool // a read/search call; a write/exec call
}

type riFactBlockAgg struct {
	kind, name      string
	tokens, carried int
	total           int // tokens summed over every request that carried the block
	lastSeq         int
	round           objects.GUID
	step, position  int
	miss            int
}

type riFactToolAgg struct {
	round                objects.GUID
	step, position, peak int
}

type riFactRepeatAgg struct {
	kind, name     string
	count          int
	ordinal        int
	round          objects.GUID
	step, position int
}

type riFactsCollector struct {
	steps    []riFactStep
	inspect  bool
	session  bool
	dropped  bool
	blocks   map[[32]byte]*riFactBlockAgg
	tools    map[string]*riFactToolAgg
	files    map[string]*riFactRepeatAgg
	calls    map[[32]byte]*riFactRepeatAgg
	cur      int // index of the step being fed, -1 when it was not recorded
	fileOrd  map[string]int
	fileName []string
	mods     map[riFactRF]*riFactMod
}

func newRIFactsCollector() *riFactsCollector {
	return &riFactsCollector{
		blocks:  make(map[[32]byte]*riFactBlockAgg),
		tools:   make(map[string]*riFactToolAgg),
		files:   make(map[string]*riFactRepeatAgg),
		calls:   make(map[[32]byte]*riFactRepeatAgg),
		fileOrd: make(map[string]int),
		mods:    make(map[riFactRF]*riFactMod),
		cur:     -1,
	}
}

// setSession marks the engine as covering a whole session, which enables the per-round ranking.
func (e *riAttributionEngine) setSession(session bool) { e.fx.session = session }

func (f *riFactsCollector) beginStep(call *riCall, round objects.GUID, step int, inspect bool) *riFactStep {
	f.inspect = inspect
	if len(f.steps) >= riFactMaxSteps {
		f.dropped = true
		f.cur = -1
		return &riFactStep{} // scratch record, never reported
	}
	st := riFactStep{round: round, step: step, start: call.start}
	if call.req != nil {
		st.model = call.req.ModelID
	}
	switch {
	case !call.start.IsZero() && call.end.After(call.start):
		st.ms = int(call.end.Sub(call.start) / time.Millisecond)
	case call.latencyMs != nil:
		st.ms = max(0, *call.latencyMs)
	}
	if u := call.usage; u != nil {
		st.out = max(0, int(u.CompletionTokens))
		st.measured = true
		st.input = max(0, int(u.PromptTokens))
		st.cached = min(max(0, int(u.PromptCachedTokens)), st.input)
	}
	f.steps = append(f.steps, st)
	f.cur = len(f.steps) - 1
	return &f.steps[f.cur]
}

// riFactToolKey mirrors the tool bucket key of the attribution engine.
func riFactToolKey(o riToolOrigin) string {
	if o.mcp {
		if o.server != "" && o.name != "" {
			return "mcp__" + o.server + "__" + o.name
		}
		return ""
	}
	return o.name
}

func riFactName(b *riBlock) string {
	for _, s := range []string{b.Name, b.tool.skill, b.tool.name} {
		if n := riSafeName(s); n != "" {
			return n
		}
	}
	return ""
}

// block observes one calibrated block of the current request. cum is the number of
// calibrated tokens before it; a prefix cache serves the first st.cached of them.
func (f *riFactsCollector) block(st *riFactStep, seq int, b *riBlock, x *riContribution, digest [32]byte, cum int) {
	f.event(st, b, x)
	t := x.tokens
	miss := 0
	if t > 0 {
		miss = max(0, cum+t-max(cum, st.cached))
	}
	if x.first {
		st.newMiss += miss
		if t > st.bigTokens {
			st.bigTokens, st.bigPosition = t, x.position
		}
	} else {
		st.repeatMiss += miss
	}
	if miss > 0 && st.boundaryPosition == 0 {
		st.boundaryPosition = x.position
	}
	if x.first && x.call {
		f.observeCall(b, x)
	}
	if t >= riFactMinBlock {
		agg := f.blocks[digest]
		if agg == nil && len(f.blocks) < riFactMaxBlocks {
			agg = &riFactBlockAgg{kind: b.Kind, name: riFactName(b), round: x.round, step: x.step, position: x.position}
			f.blocks[digest] = agg
		} else if agg == nil {
			f.dropped = true
		}
		if agg != nil {
			if agg.lastSeq != seq {
				agg.carried++
				agg.lastSeq = seq
			}
			if t > agg.tokens {
				agg.tokens, agg.round, agg.step, agg.position = t, x.round, x.step, x.position
			}
			agg.total += t
			agg.miss += miss
		}
	}
	if x.result && t > 0 {
		key := riFactToolKey(b.tool)
		if key == "" {
			return
		}
		tool := f.tools[key]
		if tool == nil && len(f.tools) < riMaxAttributionBuckets {
			tool = &riFactToolAgg{round: x.round, step: x.step, position: x.position}
			f.tools[key] = tool
		}
		if tool != nil && t > tool.peak {
			tool.peak, tool.round, tool.step, tool.position = t, x.round, x.step, x.position
		}
	}
}

// Count newly observed calls, not the later requests carrying their history. A
// matching basename does not prove that the same bytes were read twice.
func (f *riFactsCollector) observeCall(b *riBlock, x *riContribution) {
	var agg *riFactRepeatAgg
	if b.Action == "read" && b.File != "" {
		agg = f.files[b.File]
		if agg == nil && len(f.files) < riFactMaxBlocks {
			agg = &riFactRepeatAgg{kind: "file_read", name: b.File, ordinal: f.fileOrdinal(b.File), round: x.round, step: x.step, position: x.position}
			f.files[b.File] = agg
		}
	} else if b.Arguments != "" {
		h := sha256.New()
		for _, s := range []string{b.tool.server, b.tool.name, b.Name, b.Arguments} {
			fmt.Fprintf(h, "%d:%s", len(s), s)
		}
		var key [32]byte
		h.Sum(key[:0])
		agg = f.calls[key]
		if agg == nil && len(f.calls) < riFactMaxBlocks {
			agg = &riFactRepeatAgg{kind: "tool_call", name: riFactName(b), round: x.round, step: x.step, position: x.position}
			f.calls[key] = agg
		}
	}
	if agg != nil {
		agg.count++
	}
}

type riFactBreak struct {
	Seq           int    `json:"seq"`
	RoundID       string `json:"roundID"`
	Step          int    `json:"step"`
	Position      int    `json:"position"`
	UncachedDelta int    `json:"uncachedDelta"`
	LostCached    int    `json:"lostCached"`
	PrevInput     int    `json:"prevInput"`
	Input         int    `json:"input"`
	Cached        int    `json:"cached"`
	GapSec        int    `json:"gapSec,omitempty"`
	Cause         string `json:"cause"`
}

type riFactCache struct {
	Input       int           `json:"input"`
	Cached      int           `json:"cached"`
	Uncached    int           `json:"uncached"`
	HitRate     float64       `json:"hitRate"`
	TotalBreaks int           `json:"totalBreaks"`
	Breaks      []riFactBreak `json:"breaks"`
}

type riFactPoint struct {
	Seq     int    `json:"seq"`
	RoundID string `json:"roundID"`
	Step    int    `json:"step"`
	Steps   int    `json:"steps"`
	Input   int    `json:"input"`
	Min     int    `json:"min"`
	Max     int    `json:"max"`
	Uncache int    `json:"uncached"`
}

type riFactPeak struct {
	Seq     int    `json:"seq"`
	RoundID string `json:"roundID"`
	Step    int    `json:"step"`
	Input   int    `json:"input"`
}

type riFactFastest struct {
	FromSeq     int    `json:"fromSeq"`
	ToSeq       int    `json:"toSeq"`
	FromRoundID string `json:"fromRoundID"`
	FromStep    int    `json:"fromStep"`
	ToRoundID   string `json:"toRoundID"`
	ToStep      int    `json:"toStep"`
	Steps       int    `json:"steps"`
	Delta       int    `json:"delta"`
	Uncached    int    `json:"uncached"`
}

type riFactEvent struct {
	Type    string `json:"type"`
	Seq     int    `json:"seq"`
	RoundID string `json:"roundID"`
	Step    int    `json:"step"`
	From    int    `json:"from"`
	To      int    `json:"to"`
}

type riFactGrowth struct {
	Steps   int            `json:"steps"`
	Series  []riFactPoint  `json:"series"`
	Peak    *riFactPeak    `json:"peak,omitempty"`
	Fastest *riFactFastest `json:"fastest,omitempty"`
	Events  []riFactEvent  `json:"events"`
}

type riFactBigBlock struct {
	Kind          string `json:"kind"`
	Name          string `json:"name,omitempty"`
	Tokens        int    `json:"tokens"`
	Carried       int    `json:"carried"`
	CarriedTokens int    `json:"carriedTokens"`
	UncachedExtra int    `json:"uncachedTokens"`
	RoundID       string `json:"roundID"`
	Step          int    `json:"step"`
	Position      int    `json:"position"`
}

type riFactRepeat struct {
	Kind     string `json:"kind"`
	Name     string `json:"name,omitempty"`
	Count    int    `json:"count"`
	RoundID  string `json:"roundID"`
	Step     int    `json:"step"`
	Position int    `json:"position"`
}

type riFactRound struct {
	RoundID  string  `json:"roundID"`
	Index    int     `json:"index"`
	Steps    int     `json:"steps"`
	Input    int     `json:"input"`
	Uncached int     `json:"uncached"`
	Share    float64 `json:"share"`
}

type riFactFinding struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// tool_result: cumulative calibrated return volume; big_block: largest
	// single occurrence; growth: net increase; cache_break: uncached input.
	ObservedTokens int    `json:"observedTokens,omitempty"`
	RoundID        string `json:"roundID"`
	Step           int    `json:"step"`
	Position       int    `json:"position"`
	Label          string `json:"label,omitempty"`
	Count          int    `json:"count,omitempty"`
	// FromStep and ToStep bound the in-round step range of a pattern finding; Step is its start.
	FromStep int `json:"fromStep,omitempty"`
	ToStep   int `json:"toStep,omitempty"`
	// PeakTokens is only set on context_size: the largest single-step input in scope.
	PeakTokens int `json:"peakTokens,omitempty"`
}

type riFactsDoc struct {
	V            int              `json:"v"`
	Scope        string           `json:"scope"`
	Truncated    bool             `json:"truncated,omitempty"`
	Partial      bool             `json:"partial,omitempty"`
	Steps        int              `json:"steps"`
	CoveredInput int              `json:"coveredInput"`
	Cache        riFactCache      `json:"cache"`
	Growth       riFactGrowth     `json:"growth"`
	BigBlocks    []riFactBigBlock `json:"bigBlocks"`
	Repeats      []riFactRepeat   `json:"repeats"`
	Rounds       []riFactRound    `json:"rounds,omitempty"`
	Findings     []riFactFinding  `json:"findings"`
}

func riFactRoundID(g objects.GUID) string {
	if g.Type == "" && g.ID == 0 {
		return ""
	}
	return fmt.Sprintf("gid://axonhub/%s/%d", g.Type, g.ID)
}

func riFactRatio(n, d int) float64 {
	if d <= 0 || n <= 0 {
		return 0
	}
	return math.Round(float64(n)/float64(d)*10000) / 10000
}

// facts derives the version 1 facts document from everything the engine has seen.
// out must be the matching (possibly partial) result; nil means "no facts".
func (e *riAttributionEngine) facts(out *RoundAttribution) objects.JSONRawMessage {
	if out == nil || e.fx == nil || len(e.fx.steps) == 0 {
		return nil
	}
	f := e.fx
	doc := &riFactsDoc{V: riFactsVersion, Scope: "round", Steps: len(f.steps), CoveredInput: out.CoveredInput}
	if f.session {
		doc.Scope = "session"
	}
	doc.Truncated = out.Truncated || f.dropped
	doc.Partial = out.Processed < out.Total

	var measured []int // indexes into f.steps
	for i := range f.steps {
		if s := &f.steps[i]; s.measured {
			measured = append(measured, i)
			doc.Cache.Input += s.input
			doc.Cache.Cached += s.cached
		}
	}
	c := &doc.Cache
	c.Uncached = c.Input - c.Cached
	c.HitRate = riFactRatio(c.Cached, c.Input)

	// Interleave observations instead of comparing unrelated quantities such
	// as token counts, seconds and failed results against a common denominator.
	var kinds []string
	groups := make(map[string][]riFactFinding)
	emit := func(fd riFactFinding) {
		if _, exists := groups[fd.Kind]; !exists {
			kinds = append(kinds, fd.Kind)
		}
		groups[fd.Kind] = append(groups[fd.Kind], fd)
	}
	f.toolFindings(out, emit)
	f.growth(doc, measured, emit)
	f.patterns(emit)
	f.cacheBreaks(doc, measured, emit)
	f.repeats(doc, emit)
	f.bigBlocks(doc, emit)
	if f.session {
		f.rounds(doc)
	}
	doc.Findings = []riFactFinding{}
	for n := 0; len(doc.Findings) < riFactMaxFindings; n++ {
		before := len(doc.Findings)
		for _, kind := range kinds {
			if n < len(groups[kind]) && len(doc.Findings) < riFactMaxFindings {
				item := groups[kind][n]
				item.ID = fmt.Sprintf("f%d", len(doc.Findings)+1)
				doc.Findings = append(doc.Findings, item)
			}
		}
		if len(doc.Findings) == before {
			break
		}
	}
	return riFactsMarshal(doc)
}

func (f *riFactsCollector) cacheBreaks(doc *riFactsDoc, measured []int, emit func(riFactFinding)) {
	doc.Cache.Breaks = []riFactBreak{}
	var all []riFactBreak
	for n := 1; n < len(measured); n++ {
		prev, cur := &f.steps[measured[n-1]], &f.steps[measured[n]]
		miss := cur.input - cur.cached
		if miss <= riFactBreakMinMiss || miss <= prev.input/riFactBreakRatioDiv {
			continue
		}
		position := cur.bigPosition
		if position == 0 {
			position = cur.boundaryPosition
		}
		gap := 0
		if !cur.start.IsZero() && !prev.start.IsZero() {
			gap = int(cur.start.Sub(prev.start) / time.Second)
		}
		cause := "unknown"
		switch {
		case prev.model != "" && cur.model != "" && prev.model != cur.model:
			cause = "model_switch"
		case gap >= int(riFactIdleGap/time.Second):
			cause = "idle_gap"
		case cur.newMiss*2 >= miss:
			cause = "new_large_block"
		case cur.repeatMiss*2 >= miss:
			cause = "history_rewritten"
		}
		all = append(all, riFactBreak{
			Seq: measured[n] + 1, RoundID: riFactRoundID(cur.round), Step: cur.step, Position: position,
			UncachedDelta: miss, LostCached: min(miss, max(0, prev.input-cur.cached)),
			PrevInput: prev.input, Input: cur.input, Cached: cur.cached, GapSec: max(0, gap), Cause: cause,
		})
	}
	doc.Cache.TotalBreaks = len(all)
	sort.SliceStable(all, func(i, j int) bool { return all[i].UncachedDelta > all[j].UncachedDelta })
	doc.Cache.Breaks = append(doc.Cache.Breaks, all[:min(len(all), riFactMaxBreaks)]...)
	for _, b := range doc.Cache.Breaks {
		if b.LostCached > 0 {
			emit(riFactFinding{Kind: "cache_break", ObservedTokens: b.UncachedDelta, RoundID: b.RoundID, Step: b.Step, Position: b.Position, Label: b.Cause})
		}
	}
}

func (f *riFactsCollector) growth(doc *riFactsDoc, measured []int, emit func(riFactFinding)) {
	g := &doc.Growth
	g.Steps = len(measured)
	g.Series, g.Events = []riFactPoint{}, []riFactEvent{}
	if len(measured) == 0 {
		return
	}
	size := (len(measured) + riFactMaxSeries - 1) / riFactMaxSeries
	for from := 0; from < len(measured); from += size {
		first := &f.steps[measured[from]]
		p := riFactPoint{Seq: measured[from] + 1, RoundID: riFactRoundID(first.round), Step: first.step, Min: first.input, Max: first.input}
		for _, idx := range measured[from:min(from+size, len(measured))] {
			s := &f.steps[idx]
			p.Steps++
			p.Input = s.input
			p.Min, p.Max = min(p.Min, s.input), max(p.Max, s.input)
			p.Uncache += s.input - s.cached
		}
		g.Series = append(g.Series, p)
	}
	peak := measured[0]
	for _, idx := range measured {
		if f.steps[idx].input > f.steps[peak].input {
			peak = idx
		}
	}
	g.Peak = &riFactPeak{Seq: peak + 1, RoundID: riFactRoundID(f.steps[peak].round), Step: f.steps[peak].step, Input: f.steps[peak].input}

	bestFrom, bestTo, bestDelta := -1, -1, 0
	for j := 1; j < len(measured); j++ {
		for i := max(0, j-riFactGrowthWindow); i < j; i++ {
			delta := f.steps[measured[j]].input - f.steps[measured[i]].input
			if delta > bestDelta || delta == bestDelta && bestFrom >= 0 && j-i < bestTo-bestFrom {
				bestFrom, bestTo, bestDelta = i, j, delta
			}
		}
	}
	if bestFrom >= 0 && bestDelta > 0 {
		from, to := &f.steps[measured[bestFrom]], &f.steps[measured[bestTo]]
		uncached := 0
		for _, idx := range measured[bestFrom+1 : bestTo+1] {
			uncached += f.steps[idx].input - f.steps[idx].cached
		}
		g.Fastest = &riFactFastest{
			FromSeq: measured[bestFrom] + 1, ToSeq: measured[bestTo] + 1,
			FromRoundID: riFactRoundID(from.round), FromStep: from.step, ToRoundID: riFactRoundID(to.round), ToStep: to.step,
			Steps: bestTo - bestFrom, Delta: bestDelta, Uncached: uncached,
		}
		if bestDelta >= 10000 && bestDelta*5 >= f.steps[peak].input {
			fd := riFactFinding{Kind: "growth", ObservedTokens: bestDelta, RoundID: riFactRoundID(to.round), Step: to.step, Position: to.bigPosition}
			if from.round == to.round {
				fd.Step, fd.FromStep, fd.ToStep, fd.Position = from.step, from.step, to.step, 0
			}
			emit(fd)
		}
	}

	// Point at the actual peak, not the beginning of a growth window.
	if len(measured) >= riFactContextSteps && g.Peak.Input >= riFactContextPeak && g.Peak.Input > f.steps[measured[0]].input {
		emit(riFactFinding{Kind: "context_size", PeakTokens: g.Peak.Input, RoundID: g.Peak.RoundID, Step: g.Peak.Step, Count: len(measured)})
	}

	type drop struct {
		riFactEvent
		size int
	}
	var drops []drop
	for n := 1; n < len(measured); n++ {
		prev, cur := &f.steps[measured[n-1]], &f.steps[measured[n]]
		if d := prev.input - cur.input; d >= 2000 && d*10 >= prev.input*3 {
			drops = append(drops, drop{riFactEvent{Type: "compaction", Seq: measured[n] + 1, RoundID: riFactRoundID(cur.round), Step: cur.step, From: prev.input, To: cur.input}, d})
		}
	}
	sort.SliceStable(drops, func(i, j int) bool { return drops[i].size > drops[j].size })
	for _, d := range drops[:min(len(drops), riFactMaxEvents)] {
		g.Events = append(g.Events, d.riFactEvent)
	}
}

func (f *riFactsCollector) bigBlocks(doc *riFactsDoc, emit func(riFactFinding)) {
	items := make([]riFactBigBlock, 0, len(f.blocks))
	for _, b := range f.blocks {
		items = append(items, riFactBigBlock{Kind: b.kind, Name: b.name, Tokens: b.tokens, Carried: b.carried, CarriedTokens: b.total,
			UncachedExtra: b.miss, RoundID: riFactRoundID(b.round), Step: b.step, Position: b.position})
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.CarriedTokens != b.CarriedTokens {
			return a.CarriedTokens > b.CarriedTokens
		}
		if a.Tokens != b.Tokens {
			return a.Tokens > b.Tokens
		}
		if a.RoundID != b.RoundID {
			return a.RoundID < b.RoundID
		}
		if a.Step != b.Step {
			return a.Step < b.Step
		}
		return a.Position < b.Position
	})
	for _, it := range items[:min(len(items), 10)] {
		if float64(it.CarriedTokens) < float64(doc.CoveredInput)*riFactMinShare {
			continue
		}
		label := it.Name
		if label == "" {
			label = it.Kind
		}
		emit(riFactFinding{Kind: "big_block", Label: label, Count: it.Carried, ObservedTokens: it.Tokens, RoundID: it.RoundID, Step: it.Step, Position: it.Position})
	}
	doc.BigBlocks = items[:min(len(items), riFactMaxBigBlocks)]
}

func (f *riFactsCollector) repeats(doc *riFactsDoc, emit func(riFactFinding)) {
	items := []riFactRepeat{}
	collect := func(a *riFactRepeatAgg, name string) {
		if a.count < 2 {
			return
		}
		items = append(items, riFactRepeat{Kind: a.kind, Name: name, Count: a.count, RoundID: riFactRoundID(a.round), Step: a.step, Position: a.position})
	}
	for _, a := range f.files {
		collect(a, f.fileTarget(a.ordinal))
	}
	for _, a := range f.calls {
		collect(a, a.name)
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		if a.RoundID != b.RoundID {
			return a.RoundID < b.RoundID
		}
		if a.Step != b.Step {
			return a.Step < b.Step
		}
		return a.Position < b.Position
	})
	doc.Repeats = items[:min(len(items), riFactMaxRepeats)]
	for _, item := range doc.Repeats {
		kind := "repeat"
		if item.Kind == "file_read" {
			kind = "repeat_file"
		}
		emit(riFactFinding{Kind: kind, Label: item.Name, Count: item.Count, RoundID: item.RoundID, Step: item.Step, Position: item.Position})
	}
}

// Report the same calibrated volume as the tool ranking, including history.
// Unused flags arrive already cleared for partial or truncated results.
func (f *riFactsCollector) toolFindings(out *RoundAttribution, emit func(riFactFinding)) {
	var results []*RoundAttributionRow
	for _, row := range out.Rows {
		if row.Dimension == "tool" && f.tools[row.Name] != nil && row.Results > 0 && float64(row.Results) >= float64(out.CoveredInput)*riFactMinShare {
			results = append(results, row)
		}
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].Results > results[j].Results })
	for _, r := range results[:min(len(results), 5)] {
		agg := f.tools[r.Name]
		label := riSafeName(r.Name)
		if label == "" {
			label = "tool"
		}
		emit(riFactFinding{Kind: "tool_result", Label: label, ObservedTokens: r.Results, RoundID: riFactRoundID(agg.round), Step: agg.step, Position: agg.position})
	}

	carried, count, best := 0, 0, (*RoundAttributionRow)(nil)
	for _, row := range out.Rows {
		if row.Dimension != "tool" || !row.Unused {
			continue
		}
		carried += row.First + row.Repeated
		count++
		if best == nil || row.First+row.Repeated > best.First+best.Repeated {
			best = row
		}
	}
	if best == nil || out.CoveredInput <= 0 || float64(carried)/float64(out.CoveredInput) < riFactUnusedShare {
		return
	}
	label := riSafeName(best.Name)
	if label == "" {
		label = "tool"
	}
	emit(riFactFinding{Kind: "unused_definitions", Label: label, Count: count, RoundID: riFactRoundID(best.RoundID), Step: best.Step, Position: best.Position})
}

func (f *riFactsCollector) rounds(doc *riFactsDoc) {
	order := map[objects.GUID]*riFactRound{}
	var list []*riFactRound
	total := 0
	for i := range f.steps {
		s := &f.steps[i]
		a := order[s.round]
		if a == nil {
			a = &riFactRound{RoundID: riFactRoundID(s.round), Index: len(list) + 1}
			order[s.round] = a
			list = append(list, a)
		}
		a.Steps++
		a.Input += s.input
		a.Uncached += s.input - s.cached
		total += s.input
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Uncached > list[j].Uncached })
	doc.Rounds = []riFactRound{}
	for _, a := range list[:min(len(list), riFactMaxRounds)] {
		a.Share = riFactRatio(a.Input, total)
		doc.Rounds = append(doc.Rounds, *a)
	}
}

// riFactsMarshal keeps the document below riFactsMaxBytes by halving the long lists.
func riFactsMarshal(doc *riFactsDoc) objects.JSONRawMessage {
	for {
		raw, err := json.Marshal(doc)
		if err != nil {
			return nil
		}
		if len(raw) <= riFactsMaxBytes {
			return raw
		}
		doc.Truncated = true
		switch {
		case len(doc.Rounds) > 1:
			doc.Rounds = doc.Rounds[:len(doc.Rounds)/2]
		case len(doc.Repeats) > 1:
			doc.Repeats = doc.Repeats[:len(doc.Repeats)/2]
		case len(doc.BigBlocks) > 1:
			doc.BigBlocks = doc.BigBlocks[:len(doc.BigBlocks)/2]
		case len(doc.Cache.Breaks) > 1:
			doc.Cache.Breaks = doc.Cache.Breaks[:len(doc.Cache.Breaks)/2]
		case len(doc.Findings) > 1:
			doc.Findings = doc.Findings[:len(doc.Findings)/2]
		case len(doc.Growth.Series) > 1:
			doc.Growth.Series = doc.Growth.Series[:len(doc.Growth.Series)/2]
		default:
			return nil
		}
	}
}
