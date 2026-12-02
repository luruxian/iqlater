// 职责: 把一批履历事件写进数据库：一批一个事务、一个事件一个 savepoint，单个事件出错进死信，临时错误整批重试（spec 6.2）。
// 关联文件:
//   internal/server/chathistory/writer_apply.go
//   internal/server/chathistory/writer_errors.go
//   internal/server/chathistory/spill.go
//   internal/server/chathistory/archive.go
//   internal/server/chathistory/metrics.go
// 注意事项:
//   每个事件都在 contexts.WithCompany(系统身份, 事件公司) 下查询和写入，漏写条件也查不到、写不进别家公司。
//   PostgreSQL 事务里一条语句失败后整个事务不可用，直到 ROLLBACK TO SAVEPOINT；事件级错误必须先回滚到 savepoint 再继续。
//   死信、指标、AfterCommit、归档都在提交之后做：事务回滚重试时不能重复写死信、重复计数。
//   AfterCommit 用 attachCtx（服务的 soft ctx），不用批次 ctx：停止时不在 URL 下载上耗停止预算。
//   死信写盘失败时事件就丢了：除了 error 日志，还要累加 chat_history_dropped_total。
//   WriteBatch 返回 error 时调用方会把整批写进溢出文件，靠写入去重保证补写幂等。

package chathistory

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/chatattachment"
	"github.com/looplj/axonhub/internal/ent/chatclassification"
	"github.com/looplj/axonhub/internal/ent/chatconversation"
	"github.com/looplj/axonhub/internal/ent/chatfeedback"
	"github.com/looplj/axonhub/internal/ent/chatllmattempt"
	"github.com/looplj/axonhub/internal/ent/chatllmrequest"
	"github.com/looplj/axonhub/internal/ent/chatmessage"
	"github.com/looplj/axonhub/internal/log"
)

const (
	writerReason  = "chat-history-writer"
	savepointName = "chat_history_event"
)

// defaultBackoff is the wait before each of the 3 retries of a batch that failed with a transient error.
var defaultBackoff = []time.Duration{100 * time.Millisecond, 400 * time.Millisecond, 1600 * time.Millisecond}

// AttachmentStage stores the attachments of newly inserted messages.
type AttachmentStage interface {
	// InTx runs before the message rows are final: it handles the attachments in inserted, writes the attachment
	// records and rewrites inserted[i].Msg content in place (attachment parts become attachment_id references,
	// see attachmentRefPart).
	InTx(ctx context.Context, tx *ent.Tx, ev *Event, inserted []*MessageRow) error
	// AfterCommit downloads and stores the pending (URL) attachments of a committed batch.
	AfterCommit(ctx context.Context, pendingIDs []uuid.UUID)
}

type noopAttachments struct{}

func (noopAttachments) InTx(context.Context, *ent.Tx, *Event, []*MessageRow) error { return nil }
func (noopAttachments) AfterCommit(context.Context, []uuid.UUID)                   {}

// Writer writes batches of chat history events.
type Writer struct {
	client   *ent.Client
	att      AttachmentStage
	spill    *Spill
	archive  Archiver
	m        *Metrics
	currency func(context.Context) string
	backoff  []time.Duration
	// attachCtx, when set, replaces the batch ctx for AfterCommit: downloads stop when Stop begins and the rows
	// left pending are retried by SweepPending, so they never use the shutdown budget.
	attachCtx context.Context

	// afterResolve is a test hook run between Resolve and the writes of each event.
	afterResolve func(ctx context.Context, tx *ent.Tx, ev *Event, res *Resolution)
}

// NewWriter returns a writer. att, archive, m and currency may be nil.
func NewWriter(client *ent.Client, att AttachmentStage, spill *Spill, archive Archiver, m *Metrics, currency func(context.Context) string) *Writer {
	if att == nil {
		att = noopAttachments{}
	}

	if archive == nil {
		archive = noopArchiver{}
	}

	if m == nil {
		m, _ = NewMetrics(nil)
	}

	if currency == nil {
		currency = func(context.Context) string { return "" }
	}

	return &Writer{client: client, att: att, spill: spill, archive: archive, m: m, currency: currency, backoff: defaultBackoff}
}

// deadEvent is an event to dead-letter once the batch commits.
type deadEvent struct {
	ev  *Event
	err error
}

type batchResult struct {
	written []*eventOutcome
	dead    []deadEvent
}

// batchError is a failure that rolled back the whole batch; index is the event position, -1 for begin/commit.
type batchError struct {
	index int
	class errClass
	err   error
}

func (e *batchError) Error() string { return e.err.Error() }
func (e *batchError) Unwrap() error { return e.err }

// savepointError is an event error whose savepoint could not be rolled back or released; the transaction is then
// unusable, so it is classified by the savepoint failure only.
type savepointError struct {
	event error
	sp    error
}

func (e *savepointError) Error() string {
	return fmt.Sprintf("savepoint failed after %v: %v", e.event, e.sp)
}

func (e *savepointError) Unwrap() error { return e.sp }

// WriteBatch writes evs in order. nil means every event was written or dead-lettered; an error means transient
// failures outlasted the retries and the caller must spill the whole batch.
func (w *Writer) WriteBatch(ctx context.Context, evs []*Event) error {
	if len(evs) == 0 {
		return nil
	}

	start := time.Now()
	defer func() { w.m.WriteDurationSecond.Record(ctx, time.Since(start).Seconds()) }()

	var (
		last    *batchError
		suspect = -1 // event index every retry failed on with an unknown error
		streak  int
	)

	for attempt := 0; attempt <= len(w.backoff); attempt++ {
		if attempt > 0 {
			if err := sleepCtx(ctx, w.backoff[attempt-1]); err != nil {
				return fmt.Errorf("write chat history batch: %w", errors.Join(err, last))
			}
		}

		res, berr := w.tryBatch(ctx, evs)
		if berr == nil {
			w.afterCommit(ctx, evs, res)
			return nil
		}

		last = berr
		log.Warn(ctx, "failed to write chat history batch",
			log.Int("attempt", attempt+1), log.Int("events", len(evs)), log.Int("event_index", berr.index),
			log.String("error_class", berr.class.String()), log.Cause(berr.err))

		switch {
		case attempt == 0:
		case berr.index >= 0 && berr.class == errUnknown && (streak == 0 || berr.index == suspect):
			suspect, streak = berr.index, streak+1
		default:
			suspect, streak = -1, 0
		}
	}

	// Every retry failed on the same event with an error we cannot classify: treat it as that event's error so it
	// cannot keep blocking the batch, and give the rest one more try.
	if streak == len(w.backoff) && suspect >= 0 {
		rest := slices.Delete(slices.Clone(evs), suspect, suspect+1)

		res := &batchResult{}
		if len(rest) > 0 {
			var berr *batchError
			if res, berr = w.tryBatch(ctx, rest); berr != nil {
				return fmt.Errorf("write chat history batch: %w", berr)
			}
		}

		res.dead = append(res.dead, deadEvent{ev: evs[suspect], err: last.err})
		w.afterCommit(ctx, evs, res)

		return nil
	}

	return fmt.Errorf("write chat history batch: %w", last)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// tryBatch writes evs in one transaction. Event errors are collected for dead-lettering; any other error rolls
// the transaction back.
func (w *Writer) tryBatch(ctx context.Context, evs []*Event) (*batchResult, *batchError) {
	bctx := authz.WithSystemBypass(ctx, writerReason)

	tx, err := w.client.Tx(bctx)
	if err != nil {
		return nil, &batchError{index: -1, class: classifyError(err), err: fmt.Errorf("begin transaction: %w", err)}
	}

	res := &batchResult{}
	currencies := map[int]string{}

	for i, ev := range evs {
		out, err := w.writeEvent(ctx, tx, ev, currencies)
		if err == nil {
			res.written = append(res.written, out)
			continue
		}

		class := classifyError(err)
		if class == errEvent {
			res.dead = append(res.dead, deadEvent{ev: ev, err: err})
			continue
		}

		_ = tx.Rollback()

		return nil, &batchError{index: i, class: class, err: err}
	}

	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		return nil, &batchError{index: -1, class: classifyError(err), err: fmt.Errorf("commit transaction: %w", err)}
	}

	return res, nil
}

// writeEvent writes ev inside its own savepoint, rolling back to it on any error or panic.
func (w *Writer) writeEvent(ctx context.Context, tx *ent.Tx, ev *Event, currencies map[int]string) (out *eventOutcome, err error) {
	if ev == nil {
		return nil, fmt.Errorf("%w: nil event", errInvalidEvent)
	}

	ectx := contexts.WithCompany(authz.WithSystemBypass(ctx, writerReason), contexts.CompanyScope{CompanyID: ev.CompanyID})

	if _, err := tx.ExecContext(ectx, "SAVEPOINT "+savepointName); err != nil {
		return nil, fmt.Errorf("create savepoint: %w", err)
	}

	defer func() {
		if r := recover(); r != nil {
			log.Error(ctx, "chat history event write panicked",
				log.String("llm_request_id", ev.LLMRequestID.String()), log.Any("panic", r), log.Stack("stack"))

			out, err = nil, &panicError{value: r}
		}

		stmt := "RELEASE SAVEPOINT " + savepointName
		if err != nil {
			stmt = "ROLLBACK TO SAVEPOINT " + savepointName
		}

		if _, spErr := tx.ExecContext(ectx, stmt); spErr != nil {
			out, err = nil, &savepointError{event: err, sp: spErr}
			return
		}

		// ROLLBACK TO keeps the savepoint; release it so a long batch does not pile them up.
		if err != nil {
			if _, spErr := tx.ExecContext(ectx, "RELEASE SAVEPOINT "+savepointName); spErr != nil {
				out, err = nil, &savepointError{event: err, sp: spErr}
			}
		}
	}()

	currency, ok := currencies[ev.CompanyID]
	if !ok {
		currency = w.currency(ectx)
		currencies[ev.CompanyID] = currency
	}

	return w.applyEvent(ectx, tx, ev, currency)
}

// afterCommit dead-letters, records metrics, finishes pending attachments and archives the raw batch. Failures
// here are logged and never change WriteBatch's result.
func (w *Writer) afterCommit(ctx context.Context, evs []*Event, res *batchResult) {
	for _, d := range res.dead {
		w.deadLetter(ctx, d.ev, d.err)
	}

	var pending []uuid.UUID

	for _, o := range res.written {
		w.m.Written.Add(ctx, 1)

		attr := w.m.appAttr(o.ev)
		if o.res.HistoryRewritten {
			w.m.HistoryRewritten.Add(ctx, 1, attr)
		}

		if o.res.ParentInferred {
			w.m.ParentInferred.Add(ctx, 1, attr)
		}

		if o.res.Anchored {
			w.m.Anchored.Add(ctx, 1, attr)
		}

		if o.requestNonAnswer > 0 {
			w.m.StoredMessageRatio.Record(ctx, float64(o.storedNonAnswer)/float64(o.requestNonAnswer), attr)
		}

		if o.attachmentFailures > 0 {
			w.m.AttachmentFailures.Add(ctx, int64(o.attachmentFailures))
		}

		pending = append(pending, o.pendingIDs...)
	}

	actx := ctx
	if w.attachCtx != nil {
		actx = w.attachCtx
	}

	safely(ctx, "attachments_after_commit", func() {
		if len(pending) > 0 {
			w.att.AfterCommit(actx, pending)
		}
	})
	safely(ctx, "archive", func() { w.archive.Archive(ctx, evs) })
}

// deadLetter writes ev to the dead-letter file. If that fails the event is lost: besides the error log it counts
// toward chat_history_dropped_total so the loss is never silent.
func (w *Writer) deadLetter(ctx context.Context, ev *Event, cause error) {
	var err error

	switch {
	case ev == nil:
		w.m.Dropped.Add(ctx, 1)
		log.Error(ctx, "failed to dead-letter chat history event", log.Cause(errors.New("nil event")),
			log.NamedError("event_error", cause))

		return
	case w.spill == nil:
		err = errors.New("no spill configured")
	default:
		err = w.spill.DeadLetter(ev, cause)
	}

	if err == nil {
		return
	}

	w.m.Dropped.Add(ctx, 1)
	log.Error(ctx, "failed to dead-letter chat history event",
		log.String("llm_request_id", ev.LLMRequestID.String()), log.Int("company_id", ev.CompanyID),
		log.Int("project_id", ev.ProjectID), log.Cause(err), log.NamedError("event_error", cause))
}

// safely runs fn and logs a panic instead of propagating it.
func safely(ctx context.Context, op string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			log.Error(ctx, "chat history post-commit step panicked",
				log.String("op", op), log.Any("panic", r), log.Stack("stack"))
		}
	}()

	fn()
}

// SoftDeleteConversation soft-deletes a conversation with its messages, attachment records, calls, attempts,
// classifications and feedback in one transaction (spec 6.2). Rows already deleted keep their deletion time.
// ctx must allow chat history writes (system identity) and should carry the conversation's company.
func SoftDeleteConversation(ctx context.Context, client *ent.Client, id uuid.UUID) error {
	tx, err := client.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}

	now := int(time.Now().Unix())

	// in returns "column IN (SELECT id FROM table WHERE conversation_id = id)" with a fresh subquery each time.
	in := func(column, table string) func(*sql.Selector) {
		return func(s *sql.Selector) {
			sub := sql.Select("id").From(sql.Table(table)).Where(sql.EQ("conversation_id", id))
			s.Where(sql.In(s.C(column), sub))
		}
	}

	steps := []struct {
		name string
		run  func() error
	}{
		{"attachments", func() error {
			return tx.ChatAttachment.Update().Where(chatattachment.DeletedAt(0), in(chatattachment.FieldMessageID, chatmessage.Table)).
				SetDeletedAt(now).Exec(ctx)
		}},
		{"feedback", func() error {
			return tx.ChatFeedback.Update().
				Where(chatfeedback.DeletedAt(0), chatfeedback.Or(
					in(chatfeedback.FieldMessageID, chatmessage.Table),
					in(chatfeedback.FieldLlmRequestID, chatllmrequest.Table))).
				SetDeletedAt(now).Exec(ctx)
		}},
		{"attempts", func() error {
			return tx.ChatLLMAttempt.Update().Where(chatllmattempt.DeletedAt(0), in(chatllmattempt.FieldLlmRequestID, chatllmrequest.Table)).
				SetDeletedAt(now).Exec(ctx)
		}},
		{"classifications", func() error {
			return tx.ChatClassification.Update().
				Where(chatclassification.DeletedAt(0), in(chatclassification.FieldLlmRequestID, chatllmrequest.Table)).
				SetDeletedAt(now).Exec(ctx)
		}},
		{"llm requests", func() error {
			return tx.ChatLLMRequest.Update().Where(chatllmrequest.DeletedAt(0), chatllmrequest.ConversationID(id)).
				SetDeletedAt(now).Exec(ctx)
		}},
		{"messages", func() error {
			return tx.ChatMessage.Update().Where(chatmessage.DeletedAt(0), chatmessage.ConversationID(id)).
				SetDeletedAt(now).Exec(ctx)
		}},
		{"conversation", func() error {
			return tx.ChatConversation.Update().Where(chatconversation.DeletedAt(0), chatconversation.ID(id)).
				SetDeletedAt(now).Exec(ctx)
		}},
	}

	for _, s := range steps {
		if err := s.run(); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("soft delete chat %s: %w", s.name, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit soft delete: %w", err)
	}

	return nil
}
