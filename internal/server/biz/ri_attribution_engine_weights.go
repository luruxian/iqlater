// 职责: 按上下文窗口相同的七类、图片网格和两级累计舍入算法计算每步贡献。
// 关联文件:
//   internal/server/biz/ri_attribution_engine.go
//   internal/server/biz/ri_context_parse.go
//   frontend/src/features/round-insights/data/attribution.ts
// 注意事项: 图像只使用已知宽高，不使用传输字节。类别顺序和舍入顺序必须与前端一致。

package biz

import "math"

const (
	riCatSystem = iota
	riCatDefinitions
	riCatUser
	riCatInjected
	riCatSkills
	riCatAssistant
	riCatResults
)

var riCategories = [...]string{"system", "tool_definition", "user", "inject", "skill", "assistant", "tool_result"}

func riAttributionCategory(b *riBlock) int {
	switch b.Action {
	case "tool_attachment":
		return riCatResults
	case "inject_attachment":
		return riCatInjected
	case "skill_attachment":
		return riCatSkills
	case "system_attachment":
		return riCatSystem
	case "assistant_attachment":
		return riCatAssistant
	}
	switch b.Kind {
	case "system":
		return riCatSystem
	case "tool_definition", "mcp_definition":
		return riCatDefinitions
	case "user", "image", "audio", "file", "video":
		return riCatUser
	case "inject", "summary":
		return riCatInjected
	case "skill", "skill_catalog":
		return riCatSkills
	case "assistant", "tool_call", "mcp_call":
		return riCatAssistant
	case "tool_result", "mcp_result":
		return riCatResults
	}
	return -1
}

const riImageBudget = 1024

func riGridTokens(w, h float64) float64 {
	return math.Ceil(h/42)*(math.Ceil(w/42)+1) + 2
}

func riGridResize(w, h float64) (float64, float64) {
	if w*h < 544*544 {
		scale := math.Sqrt(544 * 544 / (w * h))
		w, h = math.Trunc(w*scale), math.Trunc(h*scale)
	}
	pw, ph := math.Ceil(w/14)*14, math.Ceil(h/14)*14
	if riGridTokens(pw, ph) <= riImageBudget {
		return pw, ph
	}
	aspect := h / w
	cols := math.Sqrt((riImageBudget-2)/aspect+0.25) - 0.5
	rows := cols * aspect
	if cols < 1 {
		return 42, 42 * ((riImageBudget - 2) / 2)
	}
	if rows < 1 {
		return 42 * (riImageBudget - 3), 42
	}
	scale := min(math.Trunc(cols)*42/w, math.Trunc(rows)*42/h)
	return math.Trunc(w*scale/14) * 14, math.Trunc(h*scale/14) * 14
}

func riRawTokens(b *riBlock) int {
	switch b.Kind {
	case "image":
		if b.Width <= 0 || b.Height <= 0 {
			return 0
		}
		w, h := riGridResize(float64(b.Width), float64(b.Height))
		for i := 1; i < 10; i++ {
			tokens := riGridTokens(w, h)
			if tokens > riImageBudget {
				return 0
			}
			nw, nh := riGridResize(w, h)
			if nw == w && nh == h {
				return int(tokens) + riBlockTokens
			}
			w, h = nw, nh
		}
		return 0
	case "audio", "video", "file", "opaque", "other":
		return 0
	default:
		return max(0, b.TextEstimate)
	}
}

type riShare struct {
	category, raw, tokens int
}

type riAnchor struct {
	raw, target, seen, assigned int
}

func (a *riAnchor) take(raw int) int {
	if raw == 0 || a.raw == 0 {
		return 0
	}
	a.seen += raw
	end := a.target
	if a.seen < a.raw {
		end = int(math.Round(float64(a.seen) / float64(a.raw) * float64(a.target)))
	}
	value := end - a.assigned
	a.assigned = end
	return value
}

func riCalibrate(blocks []riBlock, input int) ([]riShare, int) {
	var groups [len(riCategories)]riAnchor
	all := riAnchor{target: input}
	shares := make([]riShare, len(blocks))
	for i := range blocks {
		k := riAttributionCategory(&blocks[i])
		shares[i].category = k
		if k >= 0 {
			raw := riRawTokens(&blocks[i])
			shares[i].raw = raw
			groups[k].raw += raw
			all.raw += raw
		}
	}
	for i := range groups {
		groups[i].target = all.take(groups[i].raw)
	}
	for i := range shares {
		s := &shares[i]
		if s.raw > 0 {
			s.tokens = groups[s.category].take(s.raw)
		}
	}
	return shares, all.raw
}
