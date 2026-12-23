// 职责: 批量解析轮次实际模型的窗口与输出上限，并标注当前参考来源。
// 关联文件:
//   internal/server/biz/round_insight.go
//   internal/server/biz/catalog.go
//   internal/objects/model.go
// 注意事项: 当前模型卡片和内置目录均不是历史快照。禁止用型号后缀、峰值或请求的 max_tokens 猜测上限。

package biz

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"os"
	"strings"
	"sync"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/model"
	"github.com/looplj/axonhub/internal/ent/requestexecution"
	"github.com/looplj/axonhub/internal/objects"
)

type riLimit struct {
	Context, Output int
	Model, Source   string
}

type riLimitKey struct {
	channel int
	id      string
}

type riLimits map[riLimitKey]riLimit

func (m riLimits) add(k riLimitKey, lim objects.ModelCardLimit, source string) {
	if k.id == "" || lim.Context <= 0 || lim.Context > math.MaxInt32 {
		return
	}
	if lim.Output < 0 || lim.Output > lim.Context {
		lim.Output = 0
	}
	l := riLimit{Context: lim.Context, Output: lim.Output, Source: source}
	if old, exists := m[k]; exists {
		if old.Context != l.Context {
			l = riLimit{Source: "ambiguous"}
		} else if old.Output != l.Output {
			l.Output = 0
		}
	}
	m[k] = l
}

// Only the immutable bundled catalog is process-wide. Never query an external
// provider or cache another tenant's model configuration in this index.
var riBuiltinLimits = sync.OnceValue(func() riLimits {
	type entry struct {
		ID        string                 `json:"id"`
		Canonical string                 `json:"canonical_model_id"`
		Limit     objects.ModelCardLimit `json:"limit"`
	}
	var bundled struct {
		Providers map[string]struct {
			Models []entry `json:"models"`
		} `json:"providers"`
	}
	var extra map[string][]entry
	limits := riLimits{}
	add := func(entries []entry) {
		for _, e := range entries {
			limits.add(riLimitKey{id: e.ID}, e.Limit, "catalog")
			limits.add(riLimitKey{id: e.Canonical}, e.Limit, "catalog")
		}
	}
	if json.Unmarshal(catalogFallbackJSON, &bundled) == nil {
		for _, p := range bundled.Providers {
			add(p.Models)
		}
	}
	if json.Unmarshal(catalogExtraModelsJSON, &extra) == nil {
		for _, p := range extra {
			add(p)
		}
	}
	return limits
})

// IQLATER_CONTEXT_LIMITS is a deployment-wide JSON object keyed by exact
// upstream model IDs, for example {"vendor/model":128000}. It is a fallback
// for missing cards, not a reason to override a known channel-specific limit.
// Reject the whole document on duplicate keys or invalid values. Never log it.
func riOperatorLimits(raw string) riLimits {
	if raw == "" || len(raw) > 65536 {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	limits := riLimits{}
	for dec.More() {
		tok, err := dec.Token()
		id, ok := tok.(string)
		if err != nil || !ok || id == "" || strings.TrimSpace(id) != id {
			return nil
		}
		key := riLimitKey{id: id}
		var size int
		if _, duplicate := limits[key]; duplicate || dec.Decode(&size) != nil || size <= 0 || size > math.MaxInt32 {
			return nil
		}
		limits[key] = riLimit{Context: size, Source: "operator"}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	return limits
}

type riLimitIndex struct{ exact, alias, routes, operator, magpie riLimits }

func riIndexLimits(cards []*ent.Model) riLimitIndex {
	ix := riLimitIndex{exact: riLimits{}, alias: riLimits{}, routes: riLimits{}, operator: riOperatorLimits(os.Getenv("IQLATER_CONTEXT_LIMITS"))}
	for _, m := range cards {
		if m.ModelCard == nil {
			continue
		}
		limit := m.ModelCard.Limit
		ix.exact.add(riLimitKey{id: m.ModelID}, limit, "upstream_card")
		for _, id := range m.ModelCard.CatalogAliases {
			ix.alias.add(riLimitKey{id: id}, limit, "alias_card")
		}
		if m.Settings == nil || m.Status != model.StatusEnabled {
			continue
		}
		for _, a := range m.Settings.Associations {
			if a == nil || a.Disabled || (a.When != nil && a.When.Enabled) || a.Type != "channel_model" || a.ChannelModel == nil || a.ChannelModel.ChannelID <= 0 {
				continue
			}
			ix.routes.add(riLimitKey{a.ChannelModel.ChannelID, a.ChannelModel.ModelID}, limit, "channel_card")
		}
	}
	return ix
}

func (ix riLimitIndex) resolve(c *riCall) riLimit {
	requested := c.req.ModelID
	key := riLimitKey{c.req.ChannelID, ""}
	if c.usage != nil && c.usage.ChannelID > 0 {
		key.channel = c.usage.ChannelID
	}
	// Executions are ordered by ID. Prefer the answering attempt over earlier failed routes.
	if n := len(c.execs); n > 0 {
		chosen := c.execs[n-1]
		for i := n - 1; i >= 0; i-- {
			if c.execs[i].Status == requestexecution.StatusCompleted {
				chosen = c.execs[i]
				break
			}
		}
		if chosen.ChannelID != 0 {
			key.channel = chosen.ChannelID
		}
		key.id = chosen.ModelID
	}
	hasUpstream := key.id != ""
	if !hasUpstream {
		key.id = requested
	}
	id := riLimitKey{id: key.id}
	l, ok := ix.exact[id]
	if ok && !hasUpstream {
		l.Source = "request_card"
	}
	if !ok {
		l, ok = ix.routes[key]
	}
	if !ok {
		l, ok = ix.alias[id]
	}
	if !ok {
		l, ok = ix.operator[id]
	}
	if !ok {
		l, ok = ix.magpie[key]
	}
	if !ok {
		l, ok = riBuiltinLimits()[id]
	}
	if !ok {
		l.Source = "unknown"
	}
	l.Model = key.id
	if u := c.usage; u != nil {
		if l.Context > 0 && u.PromptTokens > int64(l.Context) {
			return riLimit{Model: key.id, Source: "inconsistent"}
		}
		if u.CompletionTokens > int64(l.Output) {
			l.Output = 0
		}
	}
	return l
}

func riContextLimits(ctx context.Context, client *ent.Client, calls []*riCall, live ...riLimits) map[int]riLimit {
	out := make(map[int]riLimit, len(calls))
	if len(calls) == 0 {
		return out
	}
	// Aliases and channel associations live inside the card/settings JSON and
	// may belong to a model whose own ID is absent from the request. Read the
	// visible library once, without fetching channel credentials or bypassing ACLs.
	var cards []*ent.Model
	if client != nil {
		rows, err := client.Model.Query().Where(model.TypeEQ(model.TypeChat), model.StatusIn(model.StatusEnabled, model.StatusDisabled)).Select(model.FieldModelID, model.FieldStatus, model.FieldModelCard, model.FieldSettings).All(ctx)
		if err == nil {
			cards = rows
		}
	}
	ix := riIndexLimits(cards)
	if len(live) > 0 {
		ix.magpie = live[0]
	}
	for _, c := range calls {
		if c != nil && c.req != nil {
			out[c.req.ID] = ix.resolve(c)
		}
	}
	return out
}
