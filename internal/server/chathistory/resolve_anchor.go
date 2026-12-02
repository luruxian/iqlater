// 职责: 会话识别的查询部分：按会话 ID 找会话、最长前缀匹配（第 2 步）、逐条锚定的候选会话和按顺序对齐（第 2a 步）。
// 关联文件:
//   internal/server/chathistory/resolve.go
//   internal/server/chathistory/normalize.go
//   internal/ent/schema/chat_message.go
//   internal/ent/schema/chat_conversation.go
// 注意事项:
//   只读不写；查询都经 ent 拦截器，按 ctx 里的公司和软删除过滤。
//   "非回答消息"条件写成字面量 role <> 'assistant'，与两个部分索引的 WHERE 一致，参数化后规划器不一定能用上部分索引。
//   会话内的"最近写入"一律按 sequence 判断；回答的 ID 在请求时就生成，早于同轮输入的 ID，按 ID 或 created_at 会排反。
//   锚定只沿当前分支（sequence 最大的消息及其祖先）按顺序对齐，每条已存消息最多对应一次，重复内容不会被误当成锚点。
//   第 2 步匹配点不在当前分支上时（客户端接着较早的分支继续）不做锚定，沿用严格匹配结果。
//   HasConversationWith 和 Join 的子查询不经拦截器，所以显式加 deleted_at = 0；公司过滤由 chat_messages 一侧保证。

package chathistory

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/chatconversation"
	"github.com/looplj/axonhub/internal/ent/chatmessage"
	"github.com/looplj/axonhub/internal/ent/predicate"
	"github.com/looplj/axonhub/internal/pkg/xtime"
)

// anchorWindow limits step 2a candidate conversations to recently active ones (spec section 7 step 2a).
const anchorWindow = 7 * 24 * time.Hour

// storedFields are the columns the resolver reads; message content is never loaded.
var storedFields = []string{
	chatmessage.FieldID, chatmessage.FieldConversationID, chatmessage.FieldParentMessageID,
	chatmessage.FieldRole, chatmessage.FieldContentHash, chatmessage.FieldPrefixHash, chatmessage.FieldSequence,
	chatmessage.FieldCreatedAt,
}

// nonAnswer matches system, user and tool rows; the literal mirrors the partial index predicate.
func nonAnswer() predicate.ChatMessage {
	return func(s *sql.Selector) {
		s.Where(sql.ExprP(s.C(chatmessage.FieldRole) + " <> 'assistant'"))
	}
}

// newerThan orders rows of one conversation by sequence, the write order. IDs and created_at are not used there:
// an answer's ID is generated at request time, before the IDs of the input written with it. Rows of different
// conversations (step 2 hits) fall back to created_at, then ID.
func newerThan(a, b *ent.ChatMessage) bool {
	if a.ConversationID == b.ConversationID {
		return a.Sequence > b.Sequence
	}

	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}

	return bytes.Compare(a.ID[:], b.ID[:]) > 0
}

// latestBy keeps, for every key, the most recently written row.
func latestBy(rows []*ent.ChatMessage, key func(*ent.ChatMessage) string) map[string]*ent.ChatMessage {
	out := make(map[string]*ent.ChatMessage, len(rows))
	for _, r := range rows {
		if cur, ok := out[key(r)]; !ok || newerThan(r, cur) {
			out[key(r)] = r
		}
	}

	return out
}

// callerConversation restricts conversations to the caller (project, user, API key, end user); empty values match NULL.
func callerConversation(ev *Event) []predicate.ChatConversation {
	ps := []predicate.ChatConversation{
		chatconversation.ProjectID(ev.ProjectID),
		chatconversation.UserID(ev.UserID),
		chatconversation.DeletedAt(0),
	}

	if ev.APIKeyID != nil {
		ps = append(ps, chatconversation.APIKeyID(*ev.APIKeyID))
	} else {
		ps = append(ps, chatconversation.APIKeyIDIsNil())
	}

	if ev.EndUserID != "" {
		ps = append(ps, chatconversation.EndUserID(ev.EndUserID))
	} else {
		ps = append(ps, chatconversation.EndUserIDIsNil())
	}

	return ps
}

// findByExternalID looks the conversation up by (project_id, user_id, external_id); nil when absent.
func findByExternalID(ctx context.Context, tx *ent.Tx, ev *Event) (*ent.ChatConversation, error) {
	conv, err := tx.ChatConversation.Query().Where(
		chatconversation.ProjectID(ev.ProjectID),
		chatconversation.UserID(ev.UserID),
		chatconversation.ExternalID(ev.ExternalID),
	).First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("find conversation by external id: %w", err)
	}

	return conv, nil
}

// prefixHits runs step 2: one query for non-answer rows whose prefix_hash is in hashes, inside convID
// when given, otherwise inside the caller's conversations.
func prefixHits(ctx context.Context, tx *ent.Tx, ev *Event, convID *uuid.UUID, hashes []string) ([]*ent.ChatMessage, error) {
	if len(hashes) == 0 {
		return nil, nil
	}

	q := tx.ChatMessage.Query().Where(
		chatmessage.ProjectID(ev.ProjectID), nonAnswer(), chatmessage.PrefixHashIn(hashes...),
	)
	if convID != nil {
		q = q.Where(chatmessage.ConversationID(*convID))
	} else {
		q = q.Where(chatmessage.HasConversationWith(callerConversation(ev)...))
	}

	rows, err := q.Select(storedFields...).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("query prefix hits: %w", err)
	}

	return rows, nil
}

// strictMatch picks the hit at the latest request position; among rows with that hash the latest written.
// pos is -1 when nothing matched.
func strictMatch(prefix []string, nonAnswerPos []int, hits []*ent.ChatMessage) (pos int, row *ent.ChatMessage) {
	byHash := latestBy(hits, func(m *ent.ChatMessage) string { return m.PrefixHash })

	for k := len(nonAnswerPos) - 1; k >= 0; k-- {
		if r, ok := byHash[prefix[nonAnswerPos[k]]]; ok {
			return nonAnswerPos[k], r
		}
	}

	return -1, nil
}

// anchorCandidate picks, among the caller's conversations active within anchorWindow, the one containing the
// most of the request's non-answer content hashes, ties broken by latest activity. The window ends at
// ev.StartedAt (now when unset). ok is false when none overlaps.
func anchorCandidate(ctx context.Context, tx *ent.Tx, ev *Event, contentHashes []string) (uuid.UUID, bool, error) {
	if len(contentHashes) == 0 {
		return uuid.Nil, false, nil
	}

	var rows []struct {
		ConversationID uuid.UUID `json:"conversation_id"`
		N              int       `json:"n"`
	}

	// Measured from the event's time so that events replayed from spill days later anchor as they would have
	// at request time.
	at := ev.StartedAt
	if at.IsZero() {
		at = xtime.UTCNow()
	}

	since := at.Add(-anchorWindow)

	err := tx.ChatMessage.Query().Where(
		chatmessage.ProjectID(ev.ProjectID), nonAnswer(), chatmessage.ContentHashIn(contentHashes...),
	).Modify(func(s *sql.Selector) {
		conv := sql.Select(chatconversation.FieldID, chatconversation.FieldLastMessageAt).
			From(sql.Table(chatconversation.Table))
		for _, p := range callerConversation(ev) {
			p(conv)
		}

		conv.Where(sql.GTE(conv.C(chatconversation.FieldLastMessageAt), since))
		conv.As("c")

		s.Join(conv).On(s.C(chatmessage.FieldConversationID), conv.C(chatconversation.FieldID))
		s.Select(
			sql.As(s.C(chatmessage.FieldConversationID), "conversation_id"),
			sql.As(fmt.Sprintf("COUNT(DISTINCT %s)", s.C(chatmessage.FieldContentHash)), "n"),
		)
		s.GroupBy(s.C(chatmessage.FieldConversationID), conv.C(chatconversation.FieldLastMessageAt))
		s.OrderBy(sql.Desc("n"), sql.Desc(conv.C(chatconversation.FieldLastMessageAt)), sql.Desc(s.C(chatmessage.FieldConversationID)))
		s.Limit(1)
	}).Scan(ctx, &rows)
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("query anchor candidate: %w", err)
	}

	if len(rows) == 0 {
		return uuid.Nil, false, nil
	}

	return rows[0].ConversationID, true, nil
}

// anyContentHash reports whether the conversation has a non-answer row whose content_hash is in contentHashes.
func anyContentHash(ctx context.Context, tx *ent.Tx, ev *Event, convID uuid.UUID, contentHashes []string) (bool, error) {
	if len(contentHashes) == 0 {
		return false, nil
	}

	ok, err := tx.ChatMessage.Query().Where(
		chatmessage.ProjectID(ev.ProjectID), chatmessage.ConversationID(convID), nonAnswer(),
		chatmessage.ContentHashIn(contentHashes...),
	).Exist(ctx)
	if err != nil {
		return false, fmt.Errorf("query anchor content hashes: %w", err)
	}

	return ok, nil
}

// currentBranch returns the non-answer rows of the conversation's current branch, i.e. the latest message by
// sequence and all its ancestors, ordered by sequence. One query loads the conversation's row skeletons
// (no content); the parent walk happens in memory.
func currentBranch(ctx context.Context, tx *ent.Tx, convID uuid.UUID) ([]*ent.ChatMessage, error) {
	rows, err := tx.ChatMessage.Query().Where(chatmessage.ConversationID(convID)).
		Select(storedFields...).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("query conversation branch: %w", err)
	}

	byID := make(map[uuid.UUID]*ent.ChatMessage, len(rows))

	var last *ent.ChatMessage

	for _, row := range rows {
		byID[row.ID] = row
		if last == nil || row.Sequence > last.Sequence {
			last = row
		}
	}

	var branch []*ent.ChatMessage

	// steps bounds the walk in case of a corrupt parent cycle.
	for cur, steps := last, 0; cur != nil && steps < len(rows); steps++ {
		if cur.Role != "assistant" {
			branch = append(branch, cur)
		}

		if cur.ParentMessageID == nil {
			break
		}

		cur = byID[*cur.ParentMessageID]
	}

	slices.Reverse(branch)

	return branch, nil
}

// alignToBranch aligns the request's non-answer messages, in order, onto branch: each one maps to the first row
// after the cursor with the same content_hash (moving the cursor past it) or stays unmapped. Every row maps at
// most once and the order is preserved, so a repeated message ("继续", an identical tool result) maps only to
// its own copy. It returns the last mapped request position (-1 when none) and the mapping.
func alignToBranch(branch []*ent.ChatMessage, content []string, nonAnswerPos []int) (int, map[int]*ent.ChatMessage) {
	aligned := map[int]*ent.ChatMessage{}
	anchor, cursor := -1, 0

	for _, p := range nonAnswerPos {
		for k := cursor; k < len(branch); k++ {
			if branch[k].ContentHash == content[p] {
				aligned[p] = branch[k]
				anchor, cursor = p, k+1

				break
			}
		}
	}

	return anchor, aligned
}

// latestMessage returns the most recently written message (largest sequence) of the conversation, or nil when it has none.
func latestMessage(ctx context.Context, tx *ent.Tx, convID uuid.UUID) (*ent.ChatMessage, error) {
	row, err := tx.ChatMessage.Query().Where(chatmessage.ConversationID(convID)).
		Order(ent.Desc(chatmessage.FieldSequence)).
		Select(storedFields...).First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("query latest message: %w", err)
	}

	return row, nil
}

// answerIndex caches answer rows of one conversation by ID and by parent.
type answerIndex struct {
	ctx      context.Context
	tx       *ent.Tx
	convID   uuid.UUID
	byID     map[uuid.UUID]*ent.ChatMessage
	children map[uuid.UUID][]*ent.ChatMessage
	loaded   map[uuid.UUID]bool // parents whose answer children are all in children
}

func newAnswerIndex(ctx context.Context, tx *ent.Tx, convID uuid.UUID) *answerIndex {
	return &answerIndex{
		ctx: ctx, tx: tx, convID: convID,
		byID:     map[uuid.UUID]*ent.ChatMessage{},
		children: map[uuid.UUID][]*ent.ChatMessage{},
		loaded:   map[uuid.UUID]bool{},
	}
}

// load fetches, in one query, answer rows whose ID is in ids or whose parent is in parents.
func (x *answerIndex) load(ids, parents []uuid.UUID) error {
	var ors []predicate.ChatMessage
	if len(ids) > 0 {
		ors = append(ors, chatmessage.IDIn(ids...))
	}

	if len(parents) > 0 {
		ors = append(ors, chatmessage.ParentMessageIDIn(parents...))
	}

	if len(ors) == 0 {
		return nil
	}

	rows, err := x.tx.ChatMessage.Query().Where(
		chatmessage.ConversationID(x.convID), chatmessage.Role("assistant"), chatmessage.Or(ors...),
	).Select(storedFields...).All(x.ctx)
	if err != nil {
		return fmt.Errorf("query answer rows: %w", err)
	}

	for _, p := range parents {
		x.loaded[p] = true
	}

	for _, r := range rows {
		if _, seen := x.byID[r.ID]; seen {
			continue
		}

		x.byID[r.ID] = r
		if r.ParentMessageID != nil {
			x.children[*r.ParentMessageID] = append(x.children[*r.ParentMessageID], r)
		}
	}

	return nil
}

// childrenOf returns the answer children of parent, querying once if they are not loaded yet.
func (x *answerIndex) childrenOf(parent uuid.UUID) ([]*ent.ChatMessage, error) {
	if !x.loaded[parent] {
		if err := x.load(nil, []uuid.UUID{parent}); err != nil {
			return nil, err
		}
	}

	return x.children[parent], nil
}

// pickAnswer applies step 4: the latest child with the same content_hash; otherwise the latest child with
// inferred = true; nil when there is no child.
func pickAnswer(children []*ent.ChatMessage, contentHash string) (row *ent.ChatMessage, inferred bool) {
	var same, latest *ent.ChatMessage

	for _, c := range children {
		if c.ContentHash == contentHash && (same == nil || newerThan(c, same)) {
			same = c
		}

		if latest == nil || newerThan(c, latest) {
			latest = c
		}
	}

	if same != nil {
		return same, false
	}

	return latest, latest != nil
}
