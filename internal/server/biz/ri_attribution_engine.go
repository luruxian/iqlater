// 职责: 流式汇总已授权请求的首次和重复输入、工具资源排行及可分摊的实际输入费用。
// 关联文件:
//   internal/server/biz/ri_attribution_types.go
//   internal/server/biz/ri_attribution_engine_weights.go
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/cost_calc.go
//   internal/server/biz/round_insight.go
// 注意事项: 每个引擎仅处理同一授权范围按时间顺序到达的请求。跨维度统计重叠；正文、参数、关联 ID 与内部摘要不进入返回值。

package biz

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
	"sort"
	"strings"

	"github.com/looplj/axonhub/internal/objects"
)

const (
	riAnonymousMCP          = "\x00mcp" // internal only; keep unknown MCP and unmarked tools separate
	riMaxAttributionIDs     = 65536
	riMaxAttributionBuckets = 2048
	riMaxAttributionRows    = 200
)

// Each digest stores only the maximum multiplicity seen so far and its current
// ordinal. Reintroducing a block after compaction is still a repeated input.
type riSeenBlock struct{ request, count, high int }

type riBucket struct {
	row           RoundAttributionRow
	lastRequest   int
	used, defined bool
	peak          int
}

type riAttributionEngine struct {
	summary                 RoundAttribution
	seq                     int
	seen                    map[[32]byte]riSeenBlock
	buckets                 map[string]map[string]*riBucket
	uncertain, uncertainMCP bool
	wrappedExec             bool
	exhausted               bool
	fx                      *riFactsCollector
}

func newRIAttributionEngine() *riAttributionEngine {
	return &riAttributionEngine{seen: make(map[[32]byte]riSeenBlock), buckets: make(map[string]map[string]*riBucket), fx: newRIFactsCollector()}
}

// Deliberately exclude round ID, wrapper size, message overhead, step number
// and calibrated weight. These can change while the carried content does not.
func riAttributionDigest(b *riBlock) [32]byte {
	h := sha256.New()
	var buf [8]byte
	args := ""
	if b.Kind == "tool_call" || b.Kind == "mcp_call" {
		args = b.Arguments
	}
	for _, s := range []string{b.Kind, b.Action, b.Name, b.tool.server, b.tool.name, b.CallID, b.Text, args, b.Fingerprint} {
		binary.LittleEndian.PutUint64(buf[:], uint64(len(s)))
		h.Write(buf[:])
		h.Write([]byte(s))
	}
	var digest [32]byte
	h.Sum(digest[:0])
	return digest
}

func (e *riAttributionEngine) first(b *riBlock) bool {
	fresh, _ := e.firstKey(b)
	return fresh
}

// firstKey also returns the block digest so the facts layer need not hash twice.
func (e *riAttributionEngine) firstKey(b *riBlock) (bool, [32]byte) {
	k := riAttributionDigest(b)
	seen := e.seen[k]
	if seen.request != e.seq {
		seen.request, seen.count = e.seq, 0
	}
	seen.count++
	fresh := seen.count > seen.high
	if fresh {
		seen.high = seen.count
	}
	e.seen[k] = seen
	return fresh, k
}

func riInputCost(items []objects.CostItem, input int) *float64 {
	var amount float64
	remaining, found := int64(input), false
	for _, item := range items {
		switch item.ItemCode {
		case objects.PriceItemCodeUsage, objects.PriceItemCodePromptCachedToken, objects.PriceItemCodeWriteCachedTokens:
			if item.Quantity < 0 || item.Quantity > remaining || item.Subtotal.IsNegative() {
				return nil
			}
			remaining -= item.Quantity
			amount += item.Subtotal.InexactFloat64()
			found = true
		}
	}
	if !found || remaining != 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return nil
	}
	return &amount
}

func riSumCost(total **float64, n float64) {
	if *total == nil {
		*total = new(float64)
	}
	**total += n
}

func (e *riAttributionEngine) bucket(dim, key string, roundID objects.GUID, step int) *riBucket {
	rows := e.buckets[dim]
	if rows == nil {
		rows = make(map[string]*riBucket)
		e.buckets[dim] = rows
	}
	if row := rows[key]; row != nil {
		return row
	}
	if len(rows) >= riMaxAttributionBuckets {
		e.summary.Truncated = true
		return nil
	}
	kind, name := dim, key
	if dim == "category" || dim == "detail" {
		kind, name = key, ""
	} else if dim == "tool" && key == riAnonymousMCP {
		// An unnamed MCP call must not merge with an anonymous ordinary call.
		kind, name = "mcp_tool", ""
	}
	row := &riBucket{row: RoundAttributionRow{Dimension: dim, Kind: kind, Name: name, RoundID: roundID, Step: step}}
	rows[key] = row
	return row
}

type riContribution struct {
	round                                        objects.GUID
	step, position                               int
	seq, raw, tokens                             int
	first, call, result, definition, definedTool bool
	cost                                         float64
	priced                                       bool
}

func (bucket *riBucket) add(x riContribution) {
	if bucket == nil {
		return
	}
	r := &bucket.row
	if bucket.lastRequest != x.seq {
		r.Occurrences++
		bucket.lastRequest = x.seq
	}
	r.Raw += x.raw
	if x.first {
		r.First += x.tokens
	} else {
		r.Repeated += x.tokens
	}
	if x.priced {
		riSumCost(&r.Cost, x.cost)
	}
	if x.definedTool {
		r.Tools++
	}
	activity := x.call || x.result
	// Prefer an actual call or result to its registration. Among comparable
	// blocks, use the largest original weight, keeping the earliest tie.
	if r.Position == 0 || (activity && !bucket.used) || (activity == bucket.used && x.raw > bucket.peak) {
		r.RoundID, r.Step, r.Position, bucket.peak = x.round, x.step, x.position, x.raw
	}
	bucket.used = bucket.used || activity
	switch {
	case x.definition:
		bucket.defined = true
		r.Definitions += x.tokens
	case x.call:
		if x.first {
			r.Calls++
		}
		r.Arguments += x.tokens
	case x.result:
		r.Results += x.tokens
	}
}

func (e *riAttributionEngine) add(call *riCall, roundID objects.GUID, step int, blocks []riBlock, inspect bool) {
	e.seq++
	s := &e.summary
	u := call.usage
	input := 0
	fact := e.fx.beginStep(call, roundID, step, inspect)
	if u != nil {
		s.Measured++
		input = int(u.PromptTokens)
		s.Input += input
		s.Output += int(u.CompletionTokens)
		s.Cached += int(u.PromptCachedTokens)
		if u.TotalCost != nil && *u.TotalCost >= 0 && !math.IsInf(*u.TotalCost, 0) {
			s.Costed++
			riSumCost(&s.TotalCost, *u.TotalCost)
		}
	}
	if len(blocks) == 0 {
		e.uncertain = true
		return
	}
	// Refuse a whole request before the history map can overflow, rather than
	// silently misclassifying its untracked entries as newly introduced.
	if e.exhausted || len(e.seen)+len(blocks) > riMaxAttributionIDs {
		e.exhausted, s.Truncated = true, true
		return
	}
	shares, raw := riCalibrate(blocks, max(0, input))
	cum := 0 // calibrated tokens before the current block, for the cached-prefix model
	covered := u != nil && input >= 0 && raw > 0
	var cost *float64
	if covered {
		s.Covered++
		s.CoveredInput += input
		s.Raw += raw
		cost = riInputCost(u.CostItems, input)
		if cost != nil {
			s.Priced++
			riSumCost(&s.InputCost, *cost)
		}
	}
	client := ""
	if call.req != nil {
		client = roundClient(call.req.UserAgent, "")
	}
	for i := range blocks {
		b, share := &blocks[i], shares[i]
		if b.Evidence == "codex_exec" {
			e.wrappedExec = true
		}
		if b.Kind == "other" {
			e.uncertain = true
		}
		if share.category < 0 {
			continue
		}
		x := riContribution{
			seq: e.seq, round: roundID, step: step, position: i + 1,
			call:       b.Kind == "tool_call" || b.Kind == "mcp_call",
			definition: share.category == riCatDefinitions || b.Kind == "skill_catalog",
			result:     share.category == riCatResults || b.Kind == "skill" || b.Action == "skill_attachment",
		}
		if share.raw == 0 && !x.call && !x.definition && !x.result {
			continue
		}
		fresh, digest := e.firstKey(b)
		x.first = fresh
		if covered && share.raw > 0 {
			x.raw, x.tokens = share.raw, share.tokens
			if x.first {
				s.First += x.tokens
			} else {
				s.Repeated += x.tokens
			}
			if cost != nil {
				x.priced = true
				if input > 0 {
					x.cost = *cost * (float64(x.tokens) / float64(input))
				} else {
					x.cost = *cost * (float64(x.raw) / float64(raw))
				}
			}
		}
		e.fx.block(fact, e.seq, b, &x, digest, cum)
		cum += x.tokens
		bucket := func(dim, key string) *riBucket { return e.bucket(dim, key, roundID, step) }
		if x.call || share.category == riCatDefinitions || share.category == riCatResults || b.Evidence == "skill_result" {
			origin := b.tool
			tool := origin.name
			if origin.mcp {
				if (origin.server == "" || tool == "") && !x.definition {
					e.uncertainMCP = true
				}
				if tool != "" && origin.server != "" {
					tool = "mcp__" + origin.server + "__" + tool
				} else {
					tool = riAnonymousMCP
				}
			} else if tool == "" && !x.definition {
				e.uncertain = true
			}
			if !origin.mcp || !x.definition || origin.name != "" {
				r := bucket("tool", tool)
				if r != nil {
					r.row.Kind = riToolKind(origin, client == "harness")
					if client == "codex" && !origin.mcp {
						switch origin.name {
						case "exec", "exec_command", "wait", "request_user_input_async", "sleep", "write_stdin":
							r.row.Kind = "codex_tool"
						}
					}
				}
				x.definedTool = x.definition && r != nil && r.row.Name != "" && !r.defined
				r.add(x)
			}
			if origin.mcp {
				service := bucket("mcp", origin.server)
				if service != nil && b.Evidence == "mcp_deferred" && !service.defined {
					service.row.Kind = "mcp_deferred"
				} else if service != nil && x.definition && b.Evidence != "mcp_deferred" {
					service.row.Kind = "mcp"
				}
				service.add(x)
			}
			if inspect && b.File != "" {
				bucket("file", b.File).add(x)
			}
		}
		if share.category == riCatSkills || b.Evidence == "skill_call" || b.tool.skill != "" {
			name := b.tool.skill
			if b.Kind == "skill" && b.Evidence != "skill_result" {
				name = b.Name
			}
			resource := bucket("skill", name)
			if resource != nil && b.Kind == "skill" && b.Evidence != "skill_result" && x.first && name != "" {
				// Direct skill injections have no corresponding tool invocation.
				resource.row.Calls++
			}
			resource.add(x)
		}
		if share.raw > 0 || x.call || x.definition {
			detail := b.Kind
			if b.Kind == "image" && share.category != riCatUser {
				detail = b.Action + ":" + b.Kind
			}
			bucket("category", riCategories[share.category]).add(x)
			bucket("detail", detail).add(x)
		}
	}
}

// Limit client-specific labels to known Harness identifiers. Other clients can
// register arbitrary functions named read, grep, etc. without revealing their origin.
func riToolKind(origin riToolOrigin, harness bool) string {
	if origin.mcp {
		return "mcp_tool"
	}
	if harness {
		switch origin.name {
		case "skill", "load_skill", "activate_skill":
			return "skill_loader"
		case "subagent", "subagent_fork", "list_agents", "wait_agent", "send_message":
			return "agent_tool"
		case "read", "edit", "write", "apply_patch", "glob", "grep", "read_image", "pwsh", "bash", "todo_write", "web_fetch", "web_search", "cua_run_code", "cordis_inspect", "job_output", "job_list", "job_kill":
			return "harness_tool"
		}
	}
	return "tool"
}

func (e *riAttributionEngine) result() *RoundAttribution {
	out := e.summary
	if out.InputCost != nil {
		out.InputCost = new(*out.InputCost)
	}
	if out.TotalCost != nil {
		out.TotalCost = new(*out.TotalCost)
	}
	out.Rows = []*RoundAttributionRow{}
	for _, rows := range e.buckets {
		if len(rows) > riMaxAttributionRows {
			out.Truncated = true
		}
	}
	for _, dim := range []string{"category", "detail", "tool", "mcp", "skill", "file"} {
		items := make([]*RoundAttributionRow, 0, len(e.buckets[dim]))
		for _, bucket := range e.buckets[dim] {
			r := bucket.row
			if r.Cost != nil {
				r.Cost = new(*r.Cost)
			}
			isMCP := dim == "mcp" || strings.HasPrefix(r.Name, "mcp__")
			r.Unused = !out.Truncated && !e.uncertain && !(isMCP && e.uncertainMCP) && (dim == "tool" || dim == "mcp") && r.Name != "" && bucket.defined && !bucket.used
			if r.Kind == "mcp_deferred" || dim == "tool" && r.Name == "exec" && e.wrappedExec {
				r.Unused = false
			}
			items = append(items, &r)
		}
		sort.Slice(items, func(i, j int) bool {
			a, b := items[i], items[j]
			if x, y := a.First+a.Repeated, b.First+b.Repeated; x != y {
				return x > y
			}
			if a.Raw != b.Raw {
				return a.Raw > b.Raw
			}
			if a.Kind != b.Kind {
				return a.Kind < b.Kind
			}
			return a.Name < b.Name
		})
		out.Rows = append(out.Rows, items[:min(len(items), riMaxAttributionRows)]...)
	}
	return &out
}
