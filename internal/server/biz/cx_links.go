// 职责: 给 Codex 子代理会话填任务名，并关联到第一次派出它的父轮次。
// 关联文件:
//   internal/server/biz/cx_subagent.go
//   internal/server/biz/cc_links.go
//   internal/server/biz/round_insight.go
// 注意事项:
//   只用 parent_turn_id 精确匹配当前结果里的 trace_id，不按时间猜测，不查数据库，不读请求正文。
//   父轮次可以属于另一个子代理，且嵌套子代理与父轮次不在同一个 thread，所以不能按 thread 限制。
//   父 trace 被空闲阈值拆成多轮时只关联到会话，因为分不清是哪一轮派出的。

package biz

import "sort"

type cxRound struct {
	group *RoundSession
	round *RoundInsight
	trace riTrace
	seg   harnessSegment
	segs  int // segments the trace was split into
}

type cxLinks struct{ rounds []cxRound }

// observe records every round, because any of them may be a parent.
func (l *cxLinks) observe(g *RoundSession, r *RoundInsight, tr riTrace, seg harnessSegment, segs int) {
	l.rounds = append(l.rounds, cxRound{g, r, tr, seg, segs})
}

func (l *cxLinks) resolve(visible []*RoundSession) {
	shown := make(map[*RoundSession]bool, len(visible))
	for _, g := range visible {
		shown[g] = true
	}
	parents := make(map[string][]cxRound) // traces.trace_id -> its rounds
	children := make(map[*RoundSession][]cxRound)
	for _, r := range l.rounds {
		if !shown[r.group] {
			continue
		}
		parents[r.trace.traceID] = append(parents[r.trace.traceID], r)
		if r.seg.cx != nil {
			children[r.group] = append(children[r.group], r)
		}
	}
	for g, rounds := range children {
		sort.SliceStable(rounds, func(i, j int) bool { return rounds[i].round.StartedAt.Before(rounds[j].round.StartedAt) })
		for _, r := range rounds {
			if r.seg.cx.name != "" {
				name := r.seg.cx.name
				g.TaskName = &name
				break
			}
		}
		// Later rounds are follow-up tasks; the session belongs to the round that spawned it.
		first := rounds[0]
		if first.seg.cx.parentTurnID == "" {
			continue
		}
		if p, ok := cxParent(parents[first.seg.cx.parentTurnID], first); ok {
			g.ParentKey = &p.group.Key
			if p.segs == 1 {
				g.ParentRoundID = &p.round.ID
			}
		}
	}
}

// cxParent returns the earliest candidate round when all of them belong to one
// other session of the same project, member and API key.
func cxParent(cands []cxRound, child cxRound) (cxRound, bool) {
	if len(cands) == 0 {
		return cxRound{}, false
	}
	p := cands[0]
	for _, c := range cands {
		if c.group != p.group || c.group == child.group || ccScopeOf(c.seg.calls[0]) != ccScopeOf(child.seg.calls[0]) {
			return cxRound{}, false
		}
		if c.round.StartedAt.Before(p.round.StartedAt) {
			p = c
		}
	}
	return p, !child.round.StartedAt.Before(p.round.StartedAt)
}
