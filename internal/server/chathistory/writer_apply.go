// 职责: 在批事务的一个 savepoint 里写入一个事件：会话、消息（冲突时改写引用）、附件、调用和尝试（spec 6.2"写入去重"）。
// 关联文件:
//   internal/server/chathistory/writer.go
//   internal/server/chathistory/writer_rows.go
//   internal/server/chathistory/resolve.go
//   internal/ent/schema/chat_message.go
//   internal/ent/schema/chat_conversation.go
// 注意事项:
//   ON CONFLICT 的 WHERE 必须写成和部分唯一索引一致的字面量（external_id IS NOT NULL、role <> 'assistant'），
//   用绑定参数时 PostgreSQL 推断不出部分索引。
//   sequence 在写入前按 NewMessages 的顺序预先分配：回答先查是否已存在，非回答写入时才知道是否冲突，
//   只有真正写入的行占用序号，所以序号连续且不会因为"先写非回答、后写回答"而颠倒。
//   created_at 在会话内严格递增（不早于会话最新一条消息），和 sequence 同序。
//   调用行已存在说明是重放，跳过尝试行；尝试没有稳定 ID，靠这一点保证重放不重复。
//   部门、用户的归属由 ProjectOwnedCompanyMixin 校验，但它的原始 SQL 不看 deleted_at，所以这里先查一次存在性。
//   回答插入撞上 ON CONFLICT 时，物理删除本事务 InTx 为它建的附件行（只按 content 里的 attachment_id 删，不碰对方的行）。

package chathistory

import (
	"bytes"
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/chatattachment"
	"github.com/looplj/axonhub/internal/ent/chatconversation"
	"github.com/looplj/axonhub/internal/ent/chatllmattempt"
	"github.com/looplj/axonhub/internal/ent/chatllmrequest"
	"github.com/looplj/axonhub/internal/ent/chatmessage"
	"github.com/looplj/axonhub/internal/ent/migrate"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
	"github.com/looplj/axonhub/internal/ent/user"
)

// eventOutcome is what a written event contributes to post-commit work and metrics.
type eventOutcome struct {
	ev  *Event
	res *Resolution
	// storedNonAnswer is the number of non-answer messages actually inserted; requestNonAnswer counts the request's.
	storedNonAnswer  int
	requestNonAnswer int
	pendingIDs       []uuid.UUID
	// attachmentFailures counts the attachment rows InTx recorded as failed; metered only after commit.
	attachmentFailures int
}

// validateEvent rejects events that can never be written.
func validateEvent(ev *Event) error {
	switch {
	case ev == nil:
		return fmt.Errorf("%w: nil event", errInvalidEvent)
	case ev.LLMRequestID == uuid.Nil:
		return fmt.Errorf("%w: missing llm_request_id", errInvalidEvent)
	case ev.CompanyID <= 0 || ev.ProjectID <= 0 || ev.UserID <= 0:
		return fmt.Errorf("%w: missing company, department or user", errInvalidEvent)
	case ev.Output != nil && ev.OutputMessageID == uuid.Nil:
		// The answer ID was returned to the client and makes replays idempotent; a generated one would duplicate.
		return fmt.Errorf("%w: answer without output_message_id", errInvalidEvent)
	}

	return nil
}

// checkOwners verifies that the department and user exist, are not deleted and belong to the event's company
// (ctx carries it, so the queries are filtered by company).
func checkOwners(ctx context.Context, tx *ent.Tx, ev *Event) error {
	ok, err := tx.Project.Query().Where(project.ID(ev.ProjectID)).Exist(ctx)
	if err != nil {
		return fmt.Errorf("check department: %w", err)
	}

	if !ok {
		return fmt.Errorf("%w: department %d not found in company %d", errInvalidEvent, ev.ProjectID, ev.CompanyID)
	}

	ok, err = tx.User.Query().Where(user.ID(ev.UserID)).Exist(ctx)
	if err != nil {
		return fmt.Errorf("check user: %w", err)
	}

	if !ok {
		return fmt.Errorf("%w: user %d not found in company %d", errInvalidEvent, ev.UserID, ev.CompanyID)
	}

	return nil
}

// applyEvent resolves and writes ev inside the caller's savepoint. ctx carries the event's company and the
// system identity.
func (w *Writer) applyEvent(ctx context.Context, tx *ent.Tx, ev *Event, currency string) (*eventOutcome, error) {
	if err := validateEvent(ev); err != nil {
		return nil, err
	}

	if err := checkOwners(ctx, tx, ev); err != nil {
		return nil, err
	}

	res, err := Resolve(ctx, tx, ev)
	if err != nil {
		return nil, fmt.Errorf("resolve conversation: %w", err)
	}

	if w.afterResolve != nil {
		w.afterResolve(ctx, tx, ev, res)
	}

	a := &applier{w: w, ctx: ctx, tx: tx, ev: ev, res: res, remap: map[uuid.UUID]uuid.UUID{}}

	return a.run(currency)
}

type applier struct {
	w     *Writer
	ctx   context.Context
	tx    *ent.Tx
	ev    *Event
	res   *Resolution
	remap map[uuid.UUID]uuid.UUID // IDs this event generated -> IDs already in the database

	nextSeq  int32
	lastTime time.Time
}

// plannedRow is a message that will be inserted (non-answers already are once planned).
type plannedRow struct {
	row     *MessageRow
	seq     int32
	at      time.Time
	output  bool
	content []byte // content as first inserted, for non-answers
	dropped bool   // an answer another writer inserted first; this event wrote nothing for it
}

func (a *applier) run(currency string) (*eventOutcome, error) {
	if err := a.writeConversation(); err != nil {
		return nil, err
	}

	if err := a.loadPosition(); err != nil {
		return nil, err
	}

	fresh, nonAnswer, err := a.insertNonAnswers()
	if err != nil {
		return nil, err
	}

	inserted := make([]*MessageRow, 0, len(fresh))
	for _, p := range fresh {
		inserted = append(inserted, p.row)
	}

	if err := a.w.att.InTx(a.ctx, a.tx, a.ev, inserted); err != nil {
		return nil, fmt.Errorf("store attachments: %w", err)
	}

	written, err := a.insertRest(fresh)
	if err != nil {
		return nil, err
	}

	if err := a.bumpConversation(written); err != nil {
		return nil, err
	}

	if err := a.writeRequest(currency); err != nil {
		return nil, err
	}

	out := &eventOutcome{ev: a.ev, res: a.res, storedNonAnswer: nonAnswer}
	for _, m := range a.ev.Messages {
		if !IsAnswer(m) {
			out.requestNonAnswer++
		}
	}

	// Only the attachment rows this event created; an answer another writer stored first has its own.
	var attIDs []uuid.UUID
	for _, p := range fresh {
		if !p.dropped {
			attIDs = append(attIDs, attachmentIDs(p.row.Msg)...)
		}
	}

	if len(attIDs) > 0 {
		rows, err := a.tx.ChatAttachment.Query().
			Where(chatattachment.IDIn(attIDs...),
				chatattachment.StatusIn(attachmentPending, attachmentFailed)).
			Select(chatattachment.FieldID, chatattachment.FieldStatus).
			All(a.ctx)
		if err != nil {
			return nil, fmt.Errorf("list pending attachments: %w", err)
		}

		for _, r := range rows {
			if r.Status == attachmentPending {
				out.pendingIDs = append(out.pendingIDs, r.ID)
			} else {
				out.attachmentFailures++
			}
		}
	}

	return out, nil
}

// writeConversation inserts a new conversation; when another writer created the same external_id first, it
// switches this event to that conversation.
func (a *applier) writeConversation() error {
	if a.res.NewConversation == nil {
		return nil
	}

	opts := []sql.ConflictOption{sql.ConflictColumns(chatconversation.FieldID)}
	external := fitColumn(migrate.ChatConversationsTable, chatconversation.FieldExternalID, a.ev.ExternalID)

	if external != "" {
		opts = []sql.ConflictOption{
			sql.ConflictColumns(chatconversation.FieldProjectID, chatconversation.FieldUserID,
				chatconversation.FieldExternalID, chatconversation.FieldDeletedAt),
			sql.ConflictWhere(sql.ExprP("external_id IS NOT NULL")),
		}
	}

	_, err := a.res.NewConversation.OnConflict(opts...).DoNothing().ID(a.ctx)
	if err == nil {
		return nil
	}

	if !errors.Is(err, stdsql.ErrNoRows) || external == "" {
		return fmt.Errorf("insert conversation: %w", err)
	}

	existing, err := a.tx.ChatConversation.Query().
		Where(chatconversation.ProjectID(a.ev.ProjectID), chatconversation.UserID(a.ev.UserID),
			chatconversation.ExternalID(external)).
		Only(a.ctx)
	if err != nil {
		return fmt.Errorf("read back conflicting conversation: %w", err)
	}

	a.res.ConversationID = existing.ID
	for _, m := range a.res.NewMessages {
		m.ConversationID = existing.ID
	}

	return nil
}

// loadPosition reads the conversation's latest sequence and message time, so new rows continue after them.
func (a *applier) loadPosition() error {
	last, err := a.tx.ChatMessage.Query().
		Where(chatmessage.ConversationID(a.res.ConversationID)).
		Order(ent.Desc(chatmessage.FieldSequence), ent.Desc(chatmessage.FieldCreatedAt)).
		First(a.ctx)

	switch {
	case ent.IsNotFound(err):
		a.nextSeq = 1
	case err != nil:
		return fmt.Errorf("read latest message: %w", err)
	default:
		a.nextSeq = last.Sequence + 1
		a.lastTime = last.CreatedAt
	}

	return nil
}

// at returns the creation time of the next row: want, but strictly after the previous row.
func (a *applier) at(want time.Time) time.Time {
	t := orNow(want).UTC().Truncate(time.Microsecond)
	if !a.lastTime.IsZero() && !t.After(a.lastTime) {
		t = a.lastTime.Add(time.Microsecond)
	}

	a.lastTime = t

	return t
}

func (a *applier) mapID(id uuid.UUID) uuid.UUID {
	if to, ok := a.remap[id]; ok {
		return to
	}

	return id
}

func (a *applier) mapParent(row *MessageRow) {
	if row.ParentID != nil {
		p := a.mapID(*row.ParentID)
		row.ParentID = &p
	}
}

func (a *applier) isOutput(i int) bool {
	return a.ev.Output != nil && i == len(a.res.NewMessages)-1
}

// insertNonAnswers walks NewMessages in order: it inserts non-answer messages (remapping the ones another writer
// stored first) and plans the answers that do not exist yet. It returns the truly new rows in order and the
// number of inserted non-answer messages.
func (a *applier) insertNonAnswers() ([]*plannedRow, int, error) {
	var answerIDs []uuid.UUID

	for _, m := range a.res.NewMessages {
		if IsAnswer(m.Msg) {
			answerIDs = append(answerIDs, m.ID)
		}
	}

	existing := map[uuid.UUID]bool{}

	if len(answerIDs) > 0 {
		ids, err := a.tx.ChatMessage.Query().Where(chatmessage.IDIn(answerIDs...)).IDs(a.ctx)
		if err != nil {
			return nil, 0, fmt.Errorf("check existing answers: %w", err)
		}

		for _, id := range ids {
			existing[id] = true
		}
	}

	var (
		fresh     []*plannedRow
		nonAnswer int
	)

	for i, row := range a.res.NewMessages {
		a.mapParent(row)

		if IsAnswer(row.Msg) {
			if existing[row.ID] {
				continue
			}

			want := a.ev.StartedAt
			if a.isOutput(i) {
				want = a.ev.FinishedAt
			}

			p := &plannedRow{row: row, seq: a.nextSeq, at: a.at(want), output: a.isOutput(i)}
			row.CreatedAt = p.at
			fresh = append(fresh, p)
			a.nextSeq++

			continue
		}

		p, err := a.insertNonAnswer(row)
		if err != nil {
			return nil, 0, err
		}

		if p != nil {
			fresh = append(fresh, p)
			nonAnswer++
		}
	}

	return fresh, nonAnswer, nil
}

// insertNonAnswer inserts one system/user/tool message. It returns nil when the (conversation, prefix_hash) row
// already exists, after remapping row.ID to it.
func (a *applier) insertNonAnswer(row *MessageRow) (*plannedRow, error) {
	prevTime := a.lastTime
	p := &plannedRow{row: row, seq: a.nextSeq, at: a.at(a.ev.StartedAt)}
	row.CreatedAt = p.at

	c, content, err := messageCreate(a.tx, a.ev, row, p.seq, p.at, false)
	if err != nil {
		return nil, err
	}

	p.content = content

	_, err = c.OnConflict(
		sql.ConflictColumns(chatmessage.FieldConversationID, chatmessage.FieldPrefixHash, chatmessage.FieldDeletedAt),
		sql.ConflictWhere(sql.ExprP("role <> 'assistant'")),
	).DoNothing().ID(a.ctx)
	if err == nil {
		a.nextSeq++
		return p, nil
	}

	if !errors.Is(err, stdsql.ErrNoRows) {
		return nil, fmt.Errorf("insert message: %w", err)
	}

	a.lastTime = prevTime

	existing, err := a.tx.ChatMessage.Query().
		Where(chatmessage.ConversationID(row.ConversationID), chatmessage.PrefixHash(row.PrefixHash),
			chatmessage.RoleNEQ("assistant")).
		Only(a.ctx)
	if err != nil {
		return nil, fmt.Errorf("read back conflicting message: %w", err)
	}

	a.remap[row.ID] = existing.ID

	return nil, nil
}

// insertRest rewrites non-answer content changed by the attachment stage and inserts the planned answers. It
// returns the number of rows written by this event.
func (a *applier) insertRest(fresh []*plannedRow) (int, error) {
	written := 0

	for _, p := range fresh {
		if p.content != nil {
			written++

			content, text, err := messageContent(p.row.Msg)
			if err != nil {
				return 0, err
			}

			if bytes.Equal(content, p.content) {
				continue
			}

			if err := a.tx.ChatMessage.UpdateOneID(p.row.ID).SetContent(content).SetContentText(text).Exec(a.ctx); err != nil {
				return 0, fmt.Errorf("update message content: %w", err)
			}

			continue
		}

		a.mapParent(p.row)

		c, _, err := messageCreate(a.tx, a.ev, p.row, p.seq, p.at, p.output)
		if err != nil {
			return 0, err
		}

		_, err = c.OnConflict(sql.ConflictColumns(chatmessage.FieldID)).DoNothing().ID(a.ctx)

		switch {
		case err == nil:
			written++
		case !errors.Is(err, stdsql.ErrNoRows):
			return 0, fmt.Errorf("insert answer: %w", err)
		default:
			// Another writer stored this answer first, with its own attachment rows: drop the ones InTx made.
			p.dropped = true

			if ids := attachmentIDs(p.row.Msg); len(ids) > 0 {
				if _, err := a.tx.ChatAttachment.Delete().Where(chatattachment.IDIn(ids...)).
					Exec(schematype.SkipSoftDelete(a.ctx)); err != nil {
					return 0, fmt.Errorf("delete attachments of conflicting answer: %w", err)
				}
			}
		}
	}

	return written, nil
}

// bumpConversation adds n to message_count and moves last_message_at forward.
func (a *applier) bumpConversation(n int) error {
	if n == 0 {
		return nil
	}

	last := a.lastTime

	err := a.tx.ChatConversation.Update().
		Where(chatconversation.ID(a.res.ConversationID)).
		AddMessageCount(int32(n)).
		Modify(func(u *sql.UpdateBuilder) {
			u.Set(chatconversation.FieldLastMessageAt, sql.ExprFunc(func(b *sql.Builder) {
				b.WriteString("GREATEST(").Ident(chatconversation.FieldLastMessageAt).Comma().Arg(last).WriteString(")")
			}))
		}).
		Exec(a.ctx)
	if err != nil {
		return fmt.Errorf("update conversation counters: %w", err)
	}

	return nil
}

// writeRequest remaps the context references and inserts the call and, unless it already existed, its attempts.
func (a *applier) writeRequest(currency string) error {
	for i, id := range a.res.ContextMessageIDs {
		a.res.ContextMessageIDs[i] = a.mapID(id)
	}

	a.res.InputMessageID = a.mapID(a.res.InputMessageID)

	var outputID *uuid.UUID
	if a.ev.Output != nil && len(a.res.NewMessages) > 0 {
		id := a.res.NewMessages[len(a.res.NewMessages)-1].ID
		outputID = &id
	}

	c, err := requestCreate(a.tx, a.ev, a.res, outputID, currency)
	if err != nil {
		return err
	}

	_, err = c.OnConflict(sql.ConflictColumns(chatllmrequest.FieldID)).DoNothing().ID(a.ctx)
	if errors.Is(err, stdsql.ErrNoRows) {
		return nil // replay: the call and its attempts were written together before
	}

	if err != nil {
		return fmt.Errorf("insert llm request: %w", err)
	}

	for i := range a.ev.Attempts {
		ac, err := attemptCreate(a.tx, a.ev, &a.ev.Attempts[i])
		if err != nil {
			return err
		}

		if err := ac.OnConflict(sql.ConflictColumns(chatllmattempt.FieldID)).DoNothing().Exec(a.ctx); err != nil &&
			!errors.Is(err, stdsql.ErrNoRows) {
			return fmt.Errorf("insert llm attempt: %w", err)
		}
	}

	return nil
}

// attachmentDirection is output for model answers and input for everything else.
func attachmentDirection(row *MessageRow) string {
	if IsAnswer(row.Msg) && !row.ClientHistory {
		return "output"
	}

	return "input"
}
