// 职责: 把 Claude Code 子代理会话唯一关联到发起它的父轮次，并给 fork 子代理补任务名。
// 关联文件:
//   internal/server/biz/cc_delegation.go
//   internal/server/biz/cc_subagent.go
//   internal/server/biz/round_session_links.go
//   internal/server/biz/round_insight.go
// 注意事项:
//   不按时间猜测：只认 agentId 或完整 prompt 指纹的一对一匹配，匹配不唯一就不关联。
//   父 trace 超过 ccLinkMaxParents 个的 thread 不解析任何正文；一次列表最多读 ccLinkMaxBodyReads 条正文。
//   预算用完时放弃整个 thread：只读到部分父正文时，有歧义的匹配可能看起来是唯一的。
//   被空闲阈值拆成多段的父 trace 不承接委派，因为分不清调用属于哪一段。

package biz

import (
	"context"
	"sort"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/log"
)

const ccLinkMaxParents = 64

// ccLinkMaxBodyReads bounds uncached body reads per ListRounds; a variable so tests can lower it.
var ccLinkMaxBodyReads = 256

// ccBodyReader spends the per-list read budget and remembers failures for one summary log.
type ccBodyReader struct {
	s       *RoundInsightService
	client  *ent.Client
	left    int
	skipped int // threads given up because the budget ran out
	failed  int
	lastErr error
}

// read reports whether the budget allowed the read; body is nil when it is unusable.
func (b *ccBodyReader) read(ctx context.Context, r *ent.Request) (body []byte, allowed bool) {
	if b.left <= 0 {
		return nil, false
	}
	b.left--
	body, err := b.s.loadTurnBody(ctx, b.client, r)
	if err != nil {
		b.failed++
		b.lastErr = err
	}
	return body, true
}

type ccRound struct {
	group *RoundSession
	round *RoundInsight
	seg   harnessSegment
	trace riTrace
	segs  int // segments the trace was split into
}

type ccLinks struct{ rounds []ccRound }

func (l *ccLinks) observe(g *RoundSession, r *RoundInsight, tr riTrace, seg harnessSegment, segs int) {
	if g.Client != "claude-code" || tr.threadID == 0 {
		return
	}
	l.rounds = append(l.rounds, ccRound{g, r, seg, tr, segs})
}

type ccScope struct{ project, user, key int }

func ccScopeOf(c *riCall) ccScope {
	return ccScope{c.req.ProjectID, c.userID, c.req.APIKeyID}
}

// ccOwner is the parent round that first carried a delegation.
type ccOwner struct {
	group *RoundSession
	round *RoundInsight
	scope ccScope
	d     ccDelegation
}

// ccTurnFor returns the parsed delegations of one finished parent request,
// from memory, then the disk index, then the body itself. An unusable body gives
// an empty turn; allowed is false only when the read budget is spent.
func (s *RoundInsightService) ccTurnFor(ctx context.Context, bodies *ccBodyReader, r *ent.Request) (turn ccTurn, allowed bool) {
	key := turnCacheKey{r.ProjectID, r.ID, r.UpdatedAt.UnixNano()}
	if v, ok := s.ccTurns.Get(key); ok {
		return v, true
	}
	if v, ok := s.index.loadCC(key); ok {
		s.ccTurns.Add(key, v)
		return v, true
	}
	body, allowed := bodies.read(ctx, r)
	if body == nil {
		return ccTurn{}, allowed
	}
	v := parseCCTurn(body)
	if ccFinished(r) {
		s.ccTurns.Add(key, v)
		s.index.saveCC(key, v)
	}
	return v, true
}

func ccFinished(r *ent.Request) bool {
	return r.Status == request.StatusCompleted || r.Status == request.StatusFailed || r.Status == request.StatusCanceled
}

func (s *RoundInsightService) resolveCCLinks(ctx context.Context, client *ent.Client, l *ccLinks, visible []*RoundSession) error {
	shown := make(map[*RoundSession]bool, len(visible))
	for _, g := range visible {
		shown[g] = true
	}
	threads := make(map[int][]ccRound)
	var order []int
	for _, r := range l.rounds {
		if threads[r.trace.threadID] == nil {
			order = append(order, r.trace.threadID)
		}
		threads[r.trace.threadID] = append(threads[r.trace.threadID], r)
	}
	bodies := &ccBodyReader{s: s, client: client, left: ccLinkMaxBodyReads}
	for _, th := range order {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !s.resolveCCThread(ctx, bodies, threads[th], shown) {
			bodies.skipped++
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if bodies.failed > 0 {
		log.Warn(ctx, "failed to load request bodies for subagent links", log.Int("count", bodies.failed), log.Cause(bodies.lastErr))
	}
	if bodies.skipped > 0 {
		log.Debug(ctx, "skipped subagent links over body read budget", log.Int("thread_count", bodies.skipped))
	}
	return nil
}

// resolveCCThread links one thread's subagents. It returns false, linking nothing, when the read budget ran out.
func (s *RoundInsightService) resolveCCThread(ctx context.Context, bodies *ccBodyReader, rounds []ccRound, shown map[*RoundSession]bool) bool {
	var children []ccRound
	parents := make(map[int][]ccRound)
	for _, r := range rounds {
		// Sessions cut from the result can neither be linked nor own a link; don't read their bodies.
		if !shown[r.group] {
			continue
		}
		if r.group.Auxiliary {
			if r.group.Rounds[0] == r.round {
				children = append(children, r)
			}
			continue
		}
		parents[r.trace.id] = append(parents[r.trace.id], r)
	}
	if len(children) == 0 || len(parents) == 0 || len(parents) > ccLinkMaxParents {
		return true
	}

	// Parse the last finished request of each parent trace, oldest round first.
	type parsed struct {
		first ccRound
		owns  bool
		turn  ccTurn
	}
	var traces []parsed
	for _, rs := range parents {
		var last *ent.Request
		for _, r := range rs {
			for _, c := range r.seg.calls {
				if ccFinished(c.req) && (last == nil || c.req.CreatedAt.After(last.CreatedAt) || (c.req.CreatedAt.Equal(last.CreatedAt) && c.req.ID > last.ID)) {
					last = c.req
				}
			}
		}
		if last == nil {
			continue
		}
		turn, allowed := s.ccTurnFor(ctx, bodies, last)
		if !allowed {
			return false
		}
		first := rs[0]
		for _, r := range rs[1:] {
			if r.round.StartedAt.Before(first.round.StartedAt) {
				first = r
			}
		}
		traces = append(traces, parsed{first: first, owns: first.segs == 1 && len(rs) == 1, turn: turn})
	}
	sort.Slice(traces, func(i, j int) bool {
		a, b := traces[i].first.round, traces[j].first.round
		if a.StartedAt.Equal(b.StartedAt) {
			return a.ID.ID < b.ID.ID
		}
		return a.StartedAt.Before(b.StartedAt)
	})

	seen := make(map[string]bool)
	owners := make(map[string]*ccOwner) // tool_use_id -> first owning round
	agentIDs := make(map[string]string) // tool_use_id -> agentId
	forked := make(map[string]bool)
	var skills []ccSkillCall
	seenSkill := make(map[string]bool)
	for _, p := range traces {
		for _, d := range p.turn.delegations {
			if seen[d.toolUseID] {
				continue
			}
			seen[d.toolUseID] = true
			if p.owns {
				owners[d.toolUseID] = &ccOwner{p.first.group, p.first.round, ccScopeOf(p.first.seg.calls[0]), d}
			}
		}
		for id, agent := range p.turn.agentIDs {
			agentIDs[id] = agent
		}
		for id := range p.turn.forked {
			forked[id] = true
		}
		for _, sk := range p.turn.skills {
			if !seenSkill[sk.toolUseID] {
				seenSkill[sk.toolUseID] = true
				skills = append(skills, sk)
			}
		}
	}

	byAgent := make(map[string][]*ccOwner)
	byDigest := make(map[[32]byte][]*ccOwner)
	for id, o := range owners {
		if agent := agentIDs[id]; agent != "" {
			byAgent[agent] = append(byAgent[agent], o)
		}
		byDigest[o.d.digest] = append(byDigest[o.d.digest], o)
	}

	// Pick at most one candidate owner per child, then keep only one-to-one pairs.
	match := make(map[*RoundSession]*ccOwner)
	claims := make(map[*ccOwner]int)
	childAgents := make(map[string]int)
	for _, c := range children {
		if c.seg.agentID != "" {
			childAgents[c.seg.agentID]++
		}
	}
	digests := make(map[*RoundSession][32]byte)
	digestCount := make(map[[32]byte]int)
	for _, c := range children {
		if c.seg.agentID != "" && len(byAgent[c.seg.agentID]) > 0 {
			continue
		}
		body, allowed := bodies.read(ctx, c.seg.calls[0].req)
		if !allowed {
			return false
		}
		if d, ok := ccPromptDigest(body); ok {
			digests[c.group] = d
			digestCount[d]++
		}
	}
	for _, c := range children {
		var cands []*ccOwner
		if c.seg.agentID != "" && len(byAgent[c.seg.agentID]) > 0 {
			if childAgents[c.seg.agentID] == 1 {
				cands = byAgent[c.seg.agentID]
			}
		} else if d, ok := digests[c.group]; ok && digestCount[d] == 1 {
			cands = byDigest[d]
		}
		if len(cands) != 1 {
			continue
		}
		o := cands[0]
		if o.scope != ccScopeOf(c.seg.calls[0]) || c.round.StartedAt.Before(o.round.StartedAt) {
			continue
		}
		match[c.group] = o
		claims[o]++
	}

	var unlinked []ccRound
	for _, c := range children {
		o := match[c.group]
		if o == nil || claims[o] != 1 {
			unlinked = append(unlinked, c)
			continue
		}
		c.group.ParentKey = &o.group.Key
		c.group.ParentRoundID = &o.round.ID
		if o.d.name != "" {
			name := o.d.name
			c.group.TaskName = &name
		}
	}

	// A forked skill reports no agent id; name the subagent only when both sides are unique.
	var forks []ccSkillCall
	for _, sk := range skills {
		if forked[sk.toolUseID] {
			forks = append(forks, sk)
		}
	}
	if len(unlinked) == 1 && len(forks) == 1 && unlinked[0].group.TaskName == nil {
		name := forks[0].skill
		unlinked[0].group.TaskName = &name
	}
	return true
}
