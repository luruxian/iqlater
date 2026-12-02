// 职责: 会话识别和增量消息（spec 第 7 节第 1–6 步）：判断一次事件属于哪个会话、哪些消息是新的，只计算不写入。
// 关联文件:
//   internal/server/chathistory/resolve_anchor.go
//   internal/server/chathistory/truncate.go
//   internal/server/chathistory/normalize.go
//   internal/server/chathistory/event.go
//   internal/ent/schema/chat_message.go
// 注意事项:
//   在调用方的事务里运行，查询要看得到同一事务里先写入的行；ctx 必须带事件所属公司和系统身份。
//   新消息的 prefix_hash 从库里匹配点（或锚点）的 prefix_hash 接着累积，不按请求重新算，锚定后下一轮才接得上。
//   sequence 不在这里分配，由写入方取会话当前最大值 + 1。
//   会话的字符串字段先按列长截断（truncate.go），external_id 截断后再查找，查找和写入用同一个值。
//   "接在最新消息后"的分支不做匹配，重放时靠 chat_llm_requests 已有该 ID 判定，不追加任何消息，否则输入会重复写入。

package chathistory

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/chatconversation"
	"github.com/looplj/axonhub/internal/ent/chatllmrequest"
	"github.com/looplj/axonhub/internal/ent/migrate"
	"github.com/looplj/axonhub/internal/pkg/xtime"
	"github.com/looplj/axonhub/llm"
)

// MessageStatusCompleted is the status of every request message and of a completed answer.
const MessageStatusCompleted = "completed"

// MessageRow is one message to insert into chat_messages.
type MessageRow struct {
	ID             uuid.UUID
	ConversationID uuid.UUID
	ParentID       *uuid.UUID
	Msg            llm.Message
	ContentHash    string
	PrefixHash     string
	Status         string
	// ClientHistory marks an answer that came from the request instead of our own output (metadata source=client_history).
	ClientHistory bool
	// CreatedAt is the created_at the writer assigns to the row; set before AttachmentStage.InTx runs, zero before.
	CreatedAt time.Time
}

// Resolution is the outcome of conversation resolution for one event.
type Resolution struct {
	ConversationID uuid.UUID
	// NewConversation is nil when the conversation already exists.
	NewConversation *ent.ChatConversationCreate
	// NewMessages are in write order; the last one is this call's answer when the event has one.
	NewMessages       []*MessageRow
	ContextMessageIDs []uuid.UUID
	InputMessageID    uuid.UUID
	HistoryRewritten  bool
	ParentInferred    bool
	// Anchored and UnmatchedContextCount report spec section 7 step 2a.
	Anchored              bool
	UnmatchedContextCount int
	// HistoryIncomplete passes ev.HistoryIncomplete through.
	HistoryIncomplete bool
}

// Resolve decides the conversation of ev and its new messages. tx must carry the event's company and the system
// identity in ctx; reads see rows written earlier in the same transaction.
func Resolve(ctx context.Context, tx *ent.Tx, ev *Event) (*Resolution, error) {
	if _, ok := contexts.GetCompanyID(ctx); !ok {
		return nil, fmt.Errorf("%w: resolve conversation: context carries no company", errInvalidEvent)
	}

	r := &resolver{
		ctx:     ctx,
		tx:      tx,
		ev:      fitConversationFields(ev),
		content: make([]string, len(ev.Messages)),
		prefix:  PrefixHashes(ev.Messages),
		used:    map[uuid.UUID]bool{},
		res:     &Resolution{HistoryIncomplete: ev.HistoryIncomplete},
	}

	for i, m := range ev.Messages {
		r.content[i] = ContentHash(m)
		if !IsAnswer(m) {
			r.nonAnswer = append(r.nonAnswer, i)
		}
	}

	if err := r.run(); err != nil {
		return nil, err
	}

	return r.res, nil
}

// fitConversationFields returns a shallow copy of ev whose conversation strings fit their columns. The same
// truncated external_id and end_user_id are used for lookup and insert, so an over-long value still finds its
// conversation. The caller's event is not modified.
func fitConversationFields(ev *Event) *Event {
	t := migrate.ChatConversationsTable
	c := *ev
	c.EndUserID = fitColumn(t, chatconversation.FieldEndUserID, ev.EndUserID)
	c.ExternalID = fitColumn(t, chatconversation.FieldExternalID, ev.ExternalID)
	c.Platform = fitColumn(t, chatconversation.FieldPlatform, ev.Platform)
	c.Application = fitColumn(t, chatconversation.FieldApplication, ev.Application)
	c.ApplicationVersion = fitColumn(t, chatconversation.FieldApplicationVersion, ev.ApplicationVersion)
	c.UserAgent = fitColumn(t, chatconversation.FieldUserAgent, ev.UserAgent)

	return &c
}

type resolver struct {
	ctx       context.Context
	tx        *ent.Tx
	ev        *Event
	content   []string           // content_hash per request message
	prefix    []string           // request prefix_hash chain per message
	nonAnswer []int              // positions of non-answer messages
	used      map[uuid.UUID]bool // stored rows already listed as context; each maps at most once
	res       *Resolution
}

func (r *resolver) run() error {
	ev := r.ev

	// Step 1: a conversation ID limits the scope to that conversation, created on first sight.
	var conv *ent.ChatConversation

	if ev.ExternalID != "" {
		var err error
		if conv, err = findByExternalID(r.ctx, r.tx, ev); err != nil {
			return err
		}

		if conv == nil {
			return r.writeNewConversation()
		}

		r.res.ConversationID = conv.ID

		// Earlier turns could not be restored, or the request has no non-answer message to match: append after
		// the latest stored message instead of matching (or rewriting from the root).
		if ev.HistoryIncomplete || len(r.nonAnswer) == 0 {
			// A replay of a written event would append its messages again with new IDs: nothing matches them.
			replayed, err := r.tx.ChatLLMRequest.Query().Where(chatllmrequest.ID(ev.LLMRequestID)).Exist(r.ctx)
			if err != nil {
				return fmt.Errorf("query llm request: %w", err)
			}

			if replayed {
				return nil
			}

			last, err := latestMessage(r.ctx, r.tx, conv.ID)
			if err != nil {
				return err
			}

			if last != nil {
				r.appendNew(0, &last.ID, last.PrefixHash)
				return nil
			}

			if len(r.nonAnswer) == 0 {
				r.appendNew(0, nil, "")
				return nil
			}
		}
	}

	// Step 2: longest strict prefix match.
	var scope *uuid.UUID
	if conv != nil {
		scope = &conv.ID
	}

	hashes := make([]string, 0, len(r.nonAnswer))
	for _, p := range r.nonAnswer {
		hashes = append(hashes, r.prefix[p])
	}

	hits, err := prefixHits(r.ctx, r.tx, ev, scope, hashes)
	if err != nil {
		return err
	}

	matchPos, matchRow := strictMatch(r.prefix, r.nonAnswer, hits)

	// Step 2a: per-message anchoring, adopted only when it lands later in the request than step 2.
	anchorPos, aligned, err := r.anchor(conv, matchPos, matchRow)
	if err != nil {
		return err
	}

	point, pointRow := matchPos, matchRow
	if anchorPos > matchPos {
		point, pointRow = anchorPos, aligned[anchorPos]
		r.res.Anchored = true
	}

	// Step 3: nothing matched.
	if point < 0 {
		if conv != nil {
			r.res.HistoryRewritten = true
			r.appendNew(0, nil, "")

			return nil
		}

		return r.writeNewConversation()
	}

	r.res.ConversationID = pointRow.ConversationID

	// Stored rows for the request's non-answer messages up to the match point: the order-preserving alignment
	// when anchored, otherwise the strict prefix hits.
	if r.res.Anchored {
		return r.extend(point, aligned)
	}

	strictRows := make([]*ent.ChatMessage, 0, len(hits))
	for _, h := range hits {
		if h.ConversationID == pointRow.ConversationID {
			strictRows = append(strictRows, h)
		}
	}

	byPrefix := latestBy(strictRows, func(m *ent.ChatMessage) string { return m.PrefixHash })
	known := map[int]*ent.ChatMessage{}

	for _, p := range r.nonAnswer {
		if p > point {
			break
		}

		if row, ok := byPrefix[r.prefix[p]]; ok {
			known[p] = row
		}
	}

	known[point] = pointRow

	return r.extend(point, known)
}

// anchor runs step 2a. It returns the anchor's request position (-1 when none) and the alignment of the request's
// non-answer positions onto the candidate conversation's current branch.
func (r *resolver) anchor(conv *ent.ChatConversation, matchPos int, matchRow *ent.ChatMessage) (int, map[int]*ent.ChatMessage, error) {
	if len(r.nonAnswer) == 0 || matchPos == r.nonAnswer[len(r.nonAnswer)-1] {
		return -1, nil, nil
	}

	var candidate uuid.UUID

	switch {
	case conv != nil:
		candidate = conv.ID
	case matchRow != nil:
		candidate = matchRow.ConversationID
	default:
		id, ok, err := anchorCandidate(r.ctx, r.tx, r.ev, distinct(r.content, r.nonAnswer))
		if err != nil || !ok {
			return -1, nil, err
		}

		candidate = id
	}

	// The anchor can only beat step 2 if a later request message exists in the conversation; checking that first
	// keeps the branch load off ordinary turns whose new input is unique.
	var later []int

	for _, p := range r.nonAnswer {
		if p > matchPos {
			later = append(later, p)
		}
	}

	ok, err := anyContentHash(r.ctx, r.tx, r.ev, candidate, distinct(r.content, later))
	if err != nil || !ok {
		return -1, nil, err
	}

	branch, err := currentBranch(r.ctx, r.tx, candidate)
	if err != nil {
		return -1, nil, err
	}

	// A strict match off the current branch means the client continues an older branch; aligning that request
	// onto the current branch would attach it to the wrong branch, so the strict result stands.
	if matchRow != nil && !slices.ContainsFunc(branch, func(m *ent.ChatMessage) bool { return m.ID == matchRow.ID }) {
		return -1, nil, nil
	}

	pos, aligned := alignToBranch(branch, r.content, r.nonAnswer)

	return pos, aligned, nil
}

// distinct returns the distinct values of hashes at positions, in first-seen order.
func distinct(hashes []string, positions []int) []string {
	seen := make(map[string]bool, len(positions))
	out := make([]string, 0, len(positions))

	for _, p := range positions {
		if !seen[hashes[p]] {
			seen[hashes[p]] = true
			out = append(out, hashes[p])
		}
	}

	return out
}

// extend maps the history up to the match point onto stored rows, applies step 4 to the answers right after
// it, and writes the rest as new messages (steps 5 and 6).
func (r *resolver) extend(point int, known map[int]*ent.ChatMessage) error {
	msgs := r.ev.Messages
	x := newAnswerIndex(r.ctx, r.tx, r.res.ConversationID)

	var ids, parents []uuid.UUID

	for _, row := range known {
		parents = append(parents, row.ID)
		if row.ParentMessageID != nil {
			ids = append(ids, *row.ParentMessageID)
		}
	}

	if err := x.load(ids, parents); err != nil {
		return err
	}

	var prevKnown *ent.ChatMessage

	for i := 0; i <= point; {
		if !IsAnswer(msgs[i]) {
			r.addContext(known[i])
			prevKnown = known[i]
			i++

			continue
		}

		j := i
		for IsAnswer(msgs[j]) {
			j++
		}

		mapped, err := r.mapHistoryAnswers(x, i, j, prevKnown, known[j])
		if err != nil {
			return err
		}

		for _, m := range mapped {
			r.addContext(m)
		}

		i = j
	}

	// Step 4: answers right after the match point are usually the client's echo of our previous answer.
	parent := known[point]
	i := point + 1

	for ; i < len(msgs) && IsAnswer(msgs[i]); i++ {
		children, err := x.childrenOf(parent.ID)
		if err != nil {
			return err
		}

		row, inferred := pickAnswer(children, r.content[i])
		if row == nil {
			break
		}

		r.res.ParentInferred = r.res.ParentInferred || inferred
		r.addContext(row)
		parent = row
	}

	r.appendNew(i, &parent.ID, known[point].PrefixHash)

	return nil
}

// mapHistoryAnswers maps the request answers in [i, j), which lie between stored non-answer rows p and q (either
// may be nil), onto stored answers: backwards along q's parents first, then forwards from p by step 4's rule.
// Unmapped answers are returned as nil.
func (r *resolver) mapHistoryAnswers(x *answerIndex, i, j int, p, q *ent.ChatMessage) ([]*ent.ChatMessage, error) {
	out := make([]*ent.ChatMessage, j-i)

	if q != nil {
		cur := q.ParentMessageID
		for t := len(out) - 1; t >= 0 && cur != nil; t-- {
			a, ok := x.byID[*cur]
			if !ok {
				break
			}

			out[t], cur = a, a.ParentMessageID
		}
	}

	for t := 0; t < len(out) && out[t] == nil && p != nil; t++ {
		children, err := x.childrenOf(p.ID)
		if err != nil {
			return nil, err
		}

		a, _ := pickAnswer(children, r.content[i+t])
		if a == nil {
			break
		}

		out[t], p = a, a
	}

	return out, nil
}

// addContext records a stored message as context, or counts it as unmatched when nil.
func (r *resolver) addContext(row *ent.ChatMessage) {
	if row == nil || r.used[row.ID] {
		r.res.UnmatchedContextCount++
		return
	}

	r.used[row.ID] = true
	r.res.ContextMessageIDs = append(r.res.ContextMessageIDs, row.ID)
	r.res.InputMessageID = row.ID
}

// writeNewConversation creates a conversation and writes every message from the root.
func (r *resolver) writeNewConversation() error {
	create, id, err := buildConversation(r.tx, r.ev)
	if err != nil {
		return err
	}

	r.res.NewConversation, r.res.ConversationID = create, id
	r.appendNew(0, nil, "")

	return nil
}

// appendNew writes request messages from start on as new rows under parent, continuing the prefix chain from prev,
// then the model answer.
func (r *resolver) appendNew(start int, parent *uuid.UUID, prev string) {
	for i := start; i < len(r.ev.Messages); i++ {
		m := r.ev.Messages[i]
		if !IsAnswer(m) {
			prev = NextPrefixHash(prev, r.content[i])
		}

		row := &MessageRow{
			ID:             uuid.Must(uuid.NewV7()),
			ConversationID: r.res.ConversationID,
			ParentID:       parent,
			Msg:            m,
			ContentHash:    r.content[i],
			PrefixHash:     prev,
			Status:         MessageStatusCompleted,
			ClientHistory:  IsAnswer(m),
		}
		r.res.NewMessages = append(r.res.NewMessages, row)
		r.res.ContextMessageIDs = append(r.res.ContextMessageIDs, row.ID)
		r.res.InputMessageID = row.ID
		parent = &row.ID
	}

	if r.ev.Output == nil {
		return
	}

	id := r.ev.OutputMessageID
	if id == uuid.Nil {
		id = uuid.Must(uuid.NewV7())
	}

	status := r.ev.OutputStatus
	if status == "" {
		status = MessageStatusCompleted
	}

	r.res.NewMessages = append(r.res.NewMessages, &MessageRow{
		ID:             id,
		ConversationID: r.res.ConversationID,
		ParentID:       parent,
		Msg:            *r.ev.Output,
		ContentHash:    ContentHash(*r.ev.Output),
		PrefixHash:     prev,
		Status:         status,
	})
}

// buildConversation builds (without saving) a conversation row from the event's caller and client fields.
func buildConversation(tx *ent.Tx, ev *Event) (*ent.ChatConversationCreate, uuid.UUID, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return nil, uuid.Nil, fmt.Errorf("new conversation id: %w", err)
	}

	lastAt := ev.FinishedAt
	if lastAt.IsZero() {
		lastAt = xtime.UTCNow()
	}

	c := tx.ChatConversation.Create().
		SetID(id).
		SetSchemaVersion(1).
		SetProjectID(ev.ProjectID).
		SetUserID(ev.UserID).
		SetNillableAPIKeyID(ev.APIKeyID).
		SetStatus("active").
		SetRoutingMode("manual").
		SetLastMessageAt(lastAt)

	optional := []struct {
		v   string
		set func(string) *ent.ChatConversationCreate
	}{
		{ev.EndUserID, c.SetEndUserID},
		{ev.ExternalID, c.SetExternalID},
		{ev.Platform, c.SetPlatform},
		{ev.Application, c.SetApplication},
		{ev.ApplicationVersion, c.SetApplicationVersion},
		{ev.UserAgent, c.SetUserAgent},
	}
	for _, o := range optional {
		if o.v != "" {
			o.set(o.v)
		}
	}

	return c, id, nil
}
