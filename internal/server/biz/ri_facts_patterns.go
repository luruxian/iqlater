// 职责: 从逐步记录里确定性地找出空转模式：重试循环、反复失败、反复改同一文件、长探索、慢请求。
// 关联文件:
//   internal/server/biz/ri_facts.go
//   internal/server/biz/ri_facts_timeline.go
// 注意事项: 模式只在同一轮内成立，跨轮不产生；fromStep/toStep 是该轮内的步号，finding 的 step 即起点。
//   步号区间只用于定位。只数实际出现的动作或结果，不把中间的正常请求算成失败、浪费或节省。
//   每次调用都从收集器状态重新计算，不写回存储字段，保证 facts() 幂等。

package biz

import (
	"sort"

	"github.com/looplj/axonhub/internal/objects"
)

const (
	riFactRetryFails  = 3     // failures of one tool/action/target ...
	riFactRetryWindow = 6     // ... within this many consecutive steps
	riFactFailedRun   = 5     // failures of one tool in a round, consecutive or not
	riFactChurn       = 5     // write/edit actions on one file in a round
	riFactExploreRun  = 12    // consecutive read/search-only steps
	riFactSlowMs      = 90000 // a request this slow ...
	riFactSlowFactor  = 2     // ... and this many times the P95 of the scope
	riFactPatternCap  = 10    // findings per pattern kind
)

type riFactFailKey struct {
	round     objects.GUID
	tool, act string
	file      int
}

func (f *riFactsCollector) patterns(emit func(riFactFinding)) {
	byRound := map[objects.GUID][]int{}
	var rounds []objects.GUID
	for i := range f.steps {
		r := f.steps[i].round
		if _, ok := byRound[r]; !ok {
			rounds = append(rounds, r)
		}
		byRound[r] = append(byRound[r], i)
	}
	count := map[string]int{}
	span := func(kind string, round objects.GUID, from, to int, label string, n int) {
		if count[kind] >= riFactPatternCap {
			return
		}
		count[kind]++
		emit(riFactFinding{Kind: kind, RoundID: riFactRoundID(round), Step: from, FromStep: from, ToStep: to, Label: label, Count: n})
	}

	// Failures per (round, tool, action, target) and per (round, tool), in step order.
	failSteps := map[riFactFailKey][]int{}
	var failKeys []riFactFailKey
	runs := map[riFactFailKey][]int{}
	var runKeys []riFactFailKey
	for i := range f.steps {
		s := &f.steps[i]
		for _, fl := range s.fails {
			k := riFactFailKey{round: s.round, tool: fl.tool, act: fl.act, file: fl.file}
			if _, ok := failSteps[k]; !ok {
				failKeys = append(failKeys, k)
			}
			failSteps[k] = append(failSteps[k], s.step)
			rk := riFactFailKey{round: s.round, tool: fl.tool}
			if _, ok := runs[rk]; !ok {
				runKeys = append(runKeys, rk)
			}
			runs[rk] = append(runs[rk], s.step)
		}
	}
	for _, k := range failKeys {
		list := failSteps[k]
		for i := 0; i < len(list); {
			j := i
			for j+1 < len(list) && list[j+1]-list[i] < riFactRetryWindow {
				j++
			}
			if j-i+1 >= riFactRetryFails {
				span("retry_loop", k.round, list[i], list[j], k.tool, j-i+1)
				i = j + 1
			} else {
				i++
			}
		}
	}
	for _, k := range runKeys {
		if list := runs[k]; len(list) >= riFactFailedRun {
			span("failed_run", k.round, list[0], list[len(list)-1], k.tool, len(list))
		}
	}

	// The same file rewritten again and again.
	keys := make([]riFactRF, 0, len(f.mods))
	for k, m := range f.mods {
		if m.n >= riFactChurn {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].round != keys[j].round {
			if keys[i].round.Type != keys[j].round.Type {
				return keys[i].round.Type < keys[j].round.Type
			}
			return keys[i].round.ID < keys[j].round.ID
		}
		return keys[i].file < keys[j].file
	})
	for _, k := range keys {
		m := f.mods[k]
		span("edit_churn", k.round, m.first, m.last, f.fileTarget(k.file), m.n)
	}

	// Long runs that only read and search, never changing or running anything.
	for _, r := range rounds {
		idx := byRound[r]
		for i := 0; i < len(idx); {
			if s := &f.steps[idx[i]]; !s.explore || s.busy {
				i++
				continue
			}
			j := i
			for j+1 < len(idx) {
				next, prev := &f.steps[idx[j+1]], &f.steps[idx[j]]
				if !next.explore || next.busy || next.step != prev.step+1 {
					break
				}
				j++
			}
			if j-i+1 >= riFactExploreRun {
				span("exploration_run", r, f.steps[idx[i]].step, f.steps[idx[j]].step, "exploration", j-i+1)
			}
			i = j + 1
		}
	}

	// Individual requests far slower than the rest of the scope.
	var all []int
	for i := range f.steps {
		if f.steps[i].ms > 0 {
			all = append(all, f.steps[i].ms)
		}
	}
	if len(all) > 0 {
		sort.Ints(all)
		p95 := all[(len(all)*95+99)/100-1]
		var slow []int
		for i := range f.steps {
			if ms := f.steps[i].ms; ms >= riFactSlowMs && ms >= riFactSlowFactor*p95 {
				slow = append(slow, i)
			}
		}
		sort.SliceStable(slow, func(a, b int) bool { return f.steps[slow[a]].ms > f.steps[slow[b]].ms })
		for _, i := range slow[:min(len(slow), 5)] {
			s := &f.steps[i]
			emit(riFactFinding{Kind: "slow_step", RoundID: riFactRoundID(s.round), Step: s.step, FromStep: s.step, ToStep: s.step, Label: "slow_step", Count: s.ms / 1000})
		}
	}
}
