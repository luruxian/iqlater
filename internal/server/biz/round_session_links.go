// 职责: 将唯一匹配的 Harness 委派任务链接到发起轮次，不根据用户提问内容推断测试来源。
// 关联文件:
//   internal/server/biz/round_session_split.go
//   internal/server/biz/round_insight.go
// 注意事项: 只匹配可见、同项目同成员同密钥的完整委派指纹；不按时间猜测或重复累计。

package biz

import (
	"crypto/sha256"
	"strings"

	"github.com/tidwall/gjson"
)

type delegation struct {
	id, name string
	digest   [32]byte
}

func readDelegation(item gjson.Result) (delegation, bool) {
	switch item.Get("name").String() {
	case "subagent", "subagent_fork":
	default:
		return delegation{}, false
	}
	args := gjson.Parse(item.Get("arguments").String())
	prompt := strings.TrimSpace(args.Get("prompt").String())
	id := item.Get("call_id").String()
	if prompt == "" || id == "" || len(id) > 256 {
		return delegation{}, false
	}
	name := strings.TrimSpace(args.Get("description").String())
	if name == "" {
		name = args.Get("name").String()
	}
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80]) + "…"
	}
	return delegation{strings.Clone(id), strings.Clone(name), sha256.Sum256([]byte(prompt))}, true
}

type taskScope struct {
	project, user, key int
	digest             [32]byte
}

type taskOwner struct {
	group *RoundSession
	round *RoundInsight
	name  string
}

type sessionLinks struct {
	owners   map[taskScope][]taskOwner
	children map[taskScope]map[*RoundSession]bool
}

func newSessionLinks() sessionLinks {
	return sessionLinks{make(map[taskScope][]taskOwner), make(map[taskScope]map[*RoundSession]bool)}
}

func (l sessionLinks) observe(g *RoundSession, r *RoundInsight, seg harnessSegment) {
	if g.Client != "harness" {
		return
	}
	c := seg.calls[0]
	scope := taskScope{project: c.req.ProjectID, user: c.userID, key: c.req.APIKeyID}
	if g.Auxiliary {
		if seg.parentTask != ([32]byte{}) {
			scope.digest = seg.parentTask
			if l.children[scope] == nil {
				l.children[scope] = make(map[*RoundSession]bool)
			}
			l.children[scope][g] = true
		}
		return
	}
	for _, d := range seg.assignments {
		scope.digest = d.digest
		l.owners[scope] = append(l.owners[scope], taskOwner{g, r, d.name})
	}
}

func (l sessionLinks) resolve(sessions []*RoundSession) {
	visible := make(map[*RoundSession]bool, len(sessions))
	for _, g := range sessions {
		visible[g] = true
	}
	for scope, children := range l.children {
		owners := l.owners[scope]
		if len(owners) != 1 || len(children) != 1 {
			continue
		}
		owner := owners[0]
		for child := range children {
			if !visible[child] || !visible[owner.group] || child.Rounds[0].StartedAt.Before(owner.round.StartedAt) {
				continue
			}
			child.ParentKey = &owner.group.Key
			child.ParentRoundID = &owner.round.ID
			if owner.name != "" {
				child.TaskName = &owner.name
			}
		}
	}
}
