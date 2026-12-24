// 职责: 生成轮次上下文的去重目录，按权限独立读取指定步骤的原始内容。
// 关联文件:
//   internal/server/biz/round_insight.go
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/ri_context_limit.go
//   internal/server/biz/ri_context_privacy.go
//   internal/server/gql/round_insight.graphql
// 注意事项: 目录不包含正文。相同块按内容和同一请求内的出现序号关联；无正文时不得臆测压缩。
//   块视图在 Raw 非空时返回 Raw；Raw 不参与块 ID，不影响 Token 统计。

package biz

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/objects"
)

type RoundContextBlock struct {
	ID, Kind, Name, File, Action, Evidence, Format       string
	Bytes                                                int
	MediaType                                            string
	Width, Height, DecodedBytes, TextBytes, TextEstimate int
	WallMs                                               *int
	Steps                                                []int
}
type RoundContextStep struct {
	RequestID                 objects.GUID
	Model, Source             string
	ContextLimit, OutputLimit int
	BlockIDs                  []string
	Available                 bool
	Event                     string
	State                     string
}
type RoundContext struct {
	Steps                 []*RoundContextStep
	Blocks                []*RoundContextBlock
	CanInspect, Truncated bool
}
type RoundContextContent struct {
	Text, Arguments string
	Truncated       bool
}

// Only expose opaque, round-scoped IDs, not fingerprints of arbitrary user text.
var riDirectoryKey = func() []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}()

func riIDs(round objects.GUID, parsed []riBlock) []string {
	seen := map[string]int{}
	ids := make([]string, 0, len(parsed))
	for _, b := range parsed {
		h := hmac.New(sha256.New, riDirectoryKey)
		// A role overhead or attachment origin can differ even for identical text/media.
		fmt.Fprintf(h, "%s:%d:%d:%d:%d:", round.Type, round.ID, b.Bytes, b.TextBytes, b.TextEstimate)
		for _, s := range []string{b.Kind, b.Name, b.CallID, b.Text, b.Arguments, b.Action, b.Evidence, b.Fingerprint} {
			fmt.Fprintf(h, "%d:", len(s))
			h.Write([]byte(s))
		}
		key := hex.EncodeToString(h.Sum(nil)[:12])
		seen[key]++
		ids = append(ids, fmt.Sprintf("%s.%d", key, seen[key]))
	}
	return ids
}

func riEvent(prev, step *RoundContextStep, current map[string]*RoundContextBlock, before, after *riCall) string {
	if prev.Model != step.Model {
		return "model"
	}
	if !prev.Available || !step.Available {
		return ""
	}
	old := make(map[string]bool, len(prev.BlockIDs))
	for _, id := range prev.BlockIDs {
		old[id] = true
	}
	summary := false
	for _, id := range step.BlockIDs {
		if !old[id] && current[id].Kind == "summary" {
			if current[id].Evidence == "compaction" || current[id].Evidence == "compaction_summary" {
				return "compact"
			}
			summary = true
		}
		delete(old, id)
	}
	if len(old) == 0 {
		return ""
	}
	if summary && before.usage != nil && after.usage != nil && after.usage.PromptTokens < before.usage.PromptTokens {
		return "suspected"
	}
	return "removed"
}

const riMaxBody = 16 << 20

func (s *RoundInsightService) ContextOverview(ctx context.Context, id objects.GUID) (*RoundContext, error) {
	return s.ContextPage(ctx, id, -1)
}

type riIndexKey struct {
	Request turnCacheKey
	Round   objects.GUID
	Inspect bool
}
type riIndexEntry struct {
	blocks  []RoundContextBlock
	expires time.Time
}

// ContextPage keeps every step's identity and usage alignment but only materializes
// eight requested steps and the preceding boundary needed for cross-page events.
func (s *RoundInsightService) ContextPage(ctx context.Context, id objects.GUID, start int) (*RoundContext, error) {
	_, segments, n, err := s.resolveRound(ctx, id)
	if err != nil || len(segments) == 0 {
		return nil, err
	}
	client := s.entFromContext(ctx)
	calls := segments[n].calls
	limits := riContextLimits(ctx, client, calls, s.magpie.snapshot())
	out := &RoundContext{CanInspect: riCanInspect(ctx), Blocks: []*RoundContextBlock{}}
	lookup := map[string]*RoundContextBlock{}
	parserKey := riCacheRound{calls[0].req.ProjectID, id}
	parser, ok := s.parsers.Get(parserKey)
	if !ok {
		parser = newRIParseCache()
		s.parsers.Add(parserKey, parser)
	}
	if start < 0 {
		start = max(0, len(calls)-8)
	}
	if start >= len(calls) {
		return nil, nil
	}
	ids := make([]int, 0, 9)
	index := make(map[int]int, len(calls))
	now := time.Now()
	cacheKey := func(r *ent.Request) riIndexKey {
		return riIndexKey{turnCacheKey{r.ProjectID, r.ID, r.UpdatedAt.UnixNano()}, id, out.CanInspect}
	}
	attach := func(i int, items []RoundContextBlock) {
		st := out.Steps[i]
		st.Available = true
		st.State = "ready"
		for _, item := range items {
			st.BlockIDs = append(st.BlockIDs, item.ID)
			entry := lookup[item.ID]
			if entry == nil {
				entry = &item
				lookup[item.ID] = entry
				out.Blocks = append(out.Blocks, entry)
			}
			entry.Steps = append(entry.Steps, i)
		}
	}
	for i, c := range calls {
		r := c.req
		limit := limits[r.ID]
		if limit.Model == "" {
			limit.Model = r.ModelID
		}
		if limit.Source == "" {
			limit.Source = "unknown"
		}
		index[r.ID] = i
		out.Steps = append(out.Steps, &RoundContextStep{State: "deferred", RequestID: objects.GUID{Type: ent.TypeRequest, ID: r.ID}, Model: limit.Model, Source: limit.Source, ContextLimit: limit.Context, OutputLimit: limit.Output, BlockIDs: []string{}})
		if i < start-1 || i >= start+8 {
			continue
		}
		if cached, ok := s.directory.Get(cacheKey(r)); ok && cached.expires.After(now) {
			attach(i, cached.blocks)
			continue
		}
		out.Steps[i].State = "missing"
		ids = append(ids, r.ID)
	}
	for _, batch := range chunkInts(ids, 4) {
		parsedRows, err := s.parseContextBatch(ctx, client, calls[0].req.ProjectID, batch, parser)
		if err != nil {
			return nil, err
		}
		for _, requestID := range batch {
			i := index[requestID]
			row := parsedRows[requestID]
			if row.state != "ready" {
				if row.state != "" {
					out.Steps[i].State = row.state
					out.Truncated = out.Truncated || row.state == "oversize"
				}
				continue
			}
			parsed, r := row.blocks, calls[i].req
			blockIDs := riIDs(id, parsed)
			items := make([]RoundContextBlock, 0, len(parsed))
			for j, b := range parsed {
				entry := RoundContextBlock{ID: blockIDs[j], Kind: b.Kind, Name: strings.Clone(b.Name), File: strings.Clone(b.File), Action: b.Action, Evidence: strings.Clone(b.Evidence), Format: b.Format, Bytes: b.Bytes, WallMs: b.WallMs, MediaType: strings.Clone(b.MediaType), Width: b.Width, Height: b.Height, DecodedBytes: b.DecodedBytes, TextBytes: b.TextBytes, TextEstimate: b.TextEstimate}
				if !out.CanInspect {
					entry.File = ""
				}
				items = append(items, entry)
			}
			attach(i, items)
			if len(items) <= 2048 && row.updated.Equal(r.UpdatedAt) {
				s.directory.Add(cacheKey(r), riIndexEntry{items, now.Add(5 * time.Minute)})
			}
		}
	}
	for _, b := range out.Blocks {
		if len(b.Steps) > 1 {
			sort.Ints(b.Steps)
		}
	}
	for i := 1; i < len(calls); i++ {
		out.Steps[i].Event = riEvent(out.Steps[i-1], out.Steps[i], lookup, calls[i-1], calls[i])
	}
	return out, nil
}

type riParsedRequest struct {
	state   string
	updated time.Time
	blocks  []riBlock
}

// Both the directory and attribution use the same size, visibility and parser
// boundaries. Discard these transient results after processing each small batch.
func (s *RoundInsightService) parseContextBatch(ctx context.Context, client *ent.Client, project int, ids []int, parser *riParseCache) (map[int]riParsedRequest, error) {
	rows, err := client.Request.Query().Where(request.IDIn(ids...), request.ProjectIDEQ(project)).Select(request.FieldID, request.FieldProjectID, request.FieldUpdatedAt, request.FieldRequestBody, request.FieldRequestBodyChunked, request.FieldDataStorageID).Order(ent.Asc(request.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	result := make(map[int]riParsedRequest, len(rows))
	valid := rows[:0]
	manifests := make(map[int]requestBodyManifest)
	for _, r := range rows {
		if r.RequestBodyChunked {
			var m requestBodyManifest
			if json.Unmarshal(r.RequestBody, &m) != nil || m.Version != 1 || m.Size < requestBodyChunkThreshold || m.Chunks < 1 {
				result[r.ID] = riParsedRequest{state: "error", updated: r.UpdatedAt}
				continue
			}
			if m.Size > riMaxBody {
				result[r.ID] = riParsedRequest{state: "oversize", updated: r.UpdatedAt}
				continue
			}
			manifests[r.ID] = m
		}
		valid = append(valid, r)
	}
	refs, err := visibleTurnChunks(ctx, client, valid, project)
	if err != nil {
		return nil, err
	}
	for _, r := range valid {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var body []byte
		if r.RequestBodyChunked {
			body, err = assembleRequestBody(manifests[r.ID], refs[r.ID])
		} else {
			body, err = s.requestService.LoadRequestBody(ctx, r)
		}
		item := riParsedRequest{updated: r.UpdatedAt}
		switch {
		case err != nil:
			item.state = "error"
		case len(body) <= 4:
			item.state = "missing"
		case len(body) > riMaxBody:
			item.state = "oversize"
		default:
			parsed := fastRIContext(body, parser)
			switch {
			case len(parsed) == 0:
				item.state = "unsupported"
			case len(parsed) > 8192:
				item.state = "oversize"
			default:
				item.state, item.blocks = "ready", parsed
			}
		}
		result[r.ID] = item
	}
	return result, nil
}

func (s *RoundInsightService) ContextContent(ctx context.Context, round, req objects.GUID, view, key string) (*RoundContextContent, error) {
	pos, allowed := -1, false
	defer func() { riAuditContent(ctx, req.ID, pos, view, allowed) }()
	if !riCanInspect(ctx) || req.Type != ent.TypeRequest || (view != "request" && view != "response" && view != "block") {
		return nil, nil
	}
	_, segments, n, err := s.resolveRound(ctx, round)
	if err != nil || len(segments) == 0 {
		return nil, err
	}
	var row *ent.Request
	for _, c := range segments[n].calls {
		if c.req.ID == req.ID {
			row = c.req
			break
		}
	}
	if row == nil {
		return nil, nil
	}
	client := s.entFromContext(ctx)
	full, err := client.Request.Query().Where(request.IDEQ(req.ID), request.ProjectIDEQ(row.ProjectID)).Only(ctx)
	if err != nil {
		return nil, nil
	}
	var body []byte
	if view == "response" {
		body, err = s.requestService.LoadResponseBody(ctx, full)
	} else {
		body, err = s.requestService.LoadRequestBody(ctx, full)
	}
	if err != nil || len(body) <= 2 || string(body) == "null" || len(body) > riMaxBody {
		return nil, nil
	}
	var text, args string
	textLimit := 1 << 20
	if view == "block" {
		parsed := parseRIContext(body)
		for i, k := range riIDs(round, parsed) {
			if k == key {
				pos = i
				break
			}
		}
		if pos < 0 {
			return nil, nil
		}
		b := parsed[pos]
		text, args = riBlockContent(b)
		if text == "" && args == "" {
			return nil, nil
		}
		switch b.Kind {
		case "image", "file", "audio", "video":
			textLimit = riMaxBody
		}
	} else {
		if !json.Valid(body) {
			return nil, nil
		}
		text = string(body)
	}
	out := &RoundContextContent{}
	clean := func(raw string, limit int) string {
		value, cut := riTruncate(raw, limit)
		out.Truncated = out.Truncated || cut
		return value
	}
	out.Text = clean(text, textLimit)
	out.Arguments = clean(args, 1<<20)
	allowed = true
	return out, nil
}

// riBlockContent 选出块视图返回的原文。解析只在 Text 为空或有片段未进入 Text 时
// 设置 Raw，因此 Raw 非空即优先返回原文；调用参数始终原样返回。
func riBlockContent(b riBlock) (text, args string) {
	if b.Raw != "" {
		return b.Raw, b.Arguments
	}
	return b.Text, b.Arguments
}

// riTruncate 按字节截断到 limit 以内，只保证不在截断处切开一个字符；
// 输入本身含非法 UTF-8 时原样透传。
func riTruncate(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	cut := limit
	for i := 0; i < utf8.UTFMax-1 && cut > 0 && !utf8.RuneStart(s[cut]); i++ {
		cut--
	}
	return s[:cut], true
}
