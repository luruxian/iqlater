// 职责: 提交后下载并上传 pending 的 URL 附件，并定期补偿进程崩溃后遗留的 pending 记录（spec 6.2、第 8 节）。
// 关联文件:
//   internal/server/chathistory/attachments.go
//   internal/server/chathistory/fetch.go
//   internal/server/chathistory/writer.go
//   internal/ent/schema/chat_attachment.go
// 注意事项:
//   每条记录先用系统身份按 project_id 查出公司，再在该公司的上下文里读写，漏写条件也碰不到别家公司的行。
//   临时失败（下载出错、上传失败）把 metadata.attempts 加 1，到 maxAttachmentAttempts 记 failed；
//   超过大小上限记 skipped，被 SSRF 规则拒绝或协议不支持记 failed，这两类重试也不会成功。
//   一条记录的数据库错误只记日志、跳过，不中断整个补偿扫描。
//   状态更新带 status='pending' 条件：多实例或补偿与 AfterCommit 同时处理同一条时只有一个生效，重复上传写的是同一个对象路径。
//   日志不打 URL（可能带签名参数）和内容，只打附件 ID 和部门。

package chathistory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"entgo.io/ent/dialect/sql"
	"github.com/google/uuid"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/chatattachment"
	"github.com/looplj/axonhub/internal/ent/migrate"
	"github.com/looplj/axonhub/internal/ent/predicate"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/log"
)

const (
	attachmentsReason = "chat-history-attachments"

	// maxAttachmentAttempts is the number of failed tries after which a pending attachment is marked failed.
	maxAttachmentAttempts = 3
	// sweepLimit bounds the rows one SweepPending call handles; the rest wait for the next sweep.
	sweepLimit = 500
)

// AfterCommit downloads and stores the pending attachments of a committed batch. Errors are logged only.
func (a *attachments) AfterCommit(ctx context.Context, pendingIDs []uuid.UUID) {
	for _, id := range pendingIDs {
		if ctx.Err() != nil {
			return // the rest stay pending for SweepPending
		}

		if _, err := a.processPending(ctx, id); err != nil {
			log.Warn(ctx, "failed to process pending chat history attachment",
				log.String("attachment_id", id.String()), log.Cause(err))
		}
	}
}

// SweepPending retries the pending attachments created more than olderThan ago and returns how many it handled.
// A row that fails with a database error is logged and skipped; an error means listing the rows failed or ctx ended.
func (a *attachments) SweepPending(ctx context.Context, olderThan time.Duration) (int, error) {
	if a.client == nil {
		return 0, errors.New("sweep pending attachments: no database client bound")
	}

	ids, err := a.client.ChatAttachment.Query().
		Where(chatattachment.Status(attachmentPending), chatattachment.CreatedAtLT(a.now().Add(-olderThan))).
		Order(ent.Asc(chatattachment.FieldCreatedAt)).
		Limit(sweepLimit).
		IDs(authz.WithSystemBypass(ctx, attachmentsReason))
	if err != nil {
		return 0, fmt.Errorf("list pending attachments: %w", err)
	}

	n := 0

	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return n, err
		}

		handled, err := a.processPending(ctx, id)
		if err != nil {
			// One bad row must not block the others; it stays pending for the next sweep.
			log.Warn(ctx, "failed to sweep pending chat history attachment",
				log.String("attachment_id", id.String()), log.Cause(err))

			continue
		}

		if handled {
			n++
		}
	}

	return n, nil
}

// pendingFailure is how a failed try ends: retry later, or a final status.
type pendingFailure struct {
	status string // attachmentPending (retry), attachmentSkipped or attachmentFailed
	reason string
}

// processPending downloads and stores one pending attachment. It reports false when the row is gone or no longer
// pending; only database errors are returned.
func (a *attachments) processPending(ctx context.Context, id uuid.UUID) (bool, error) {
	if a.client == nil {
		return false, errors.New("no database client bound")
	}

	bctx := authz.WithSystemBypass(ctx, attachmentsReason)

	row, err := a.client.ChatAttachment.Get(bctx, id)
	if ent.IsNotFound(err) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("read attachment: %w", err)
	}

	if row.Status != attachmentPending {
		return false, nil
	}

	proj, err := a.client.Project.Query().Where(project.ID(row.ProjectID)).Only(bctx)
	if ent.IsNotFound(err) {
		return true, a.finish(bctx, row, pendingFailure{attachmentFailed, "department not found"})
	}

	if err != nil {
		return false, fmt.Errorf("read department: %w", err)
	}

	cctx := contexts.WithCompany(bctx, contexts.CompanyScope{CompanyID: proj.CompanyID})

	msg, err := a.client.ChatMessage.Get(cctx, row.MessageID)
	if ent.IsNotFound(err) {
		return true, a.finish(cctx, row, pendingFailure{attachmentFailed, "message not found"})
	}

	if err != nil {
		return false, fmt.Errorf("read message: %w", err)
	}

	conv, err := a.client.ChatConversation.Get(cctx, msg.ConversationID)
	if ent.IsNotFound(err) {
		return true, a.finish(cctx, row, pendingFailure{attachmentFailed, "conversation not found"})
	}

	if err != nil {
		return false, fmt.Errorf("read conversation: %w", err)
	}

	sourceURL := ""
	if row.SourceURL != nil {
		sourceURL = *row.SourceURL
	}

	body, served, err := a.fetcher.Fetch(ctx, sourceURL)

	switch {
	case errors.Is(err, ErrTooLarge):
		return true, a.finish(cctx, row, pendingFailure{attachmentSkipped, err.Error()})
	case errors.Is(err, ErrBlockedAddress), errors.Is(err, ErrBadScheme):
		return true, a.finish(cctx, row, pendingFailure{attachmentFailed, err.Error()})
	case err != nil:
		return true, a.finish(cctx, row, pendingFailure{attachmentPending, err.Error()})
	}

	declared := ""
	if row.MimeType != nil {
		declared = *row.MimeType
	}

	mimeType := contentMIME(declared, served, body)
	key := ObjectKey(proj.CompanyID, row.ProjectID, conv.UserID, msg.CreatedAt, msg.ConversationID, msg.ID, int(row.PartIndex), mimeType)

	if err := a.store.Put(ctx, key, body, mimeType); err != nil {
		return true, a.finish(cctx, row, pendingFailure{attachmentPending, err.Error()})
	}

	u := a.client.ChatAttachment.Update().
		Where(chatattachment.ID(row.ID), chatattachment.Status(attachmentPending)).
		SetStatus(attachmentStored).
		SetMimeType(fitColumn(migrate.ChatAttachmentsTable, chatattachment.FieldMimeType, mimeType)).
		ClearError()
	setStoredFields(u.Mutation(), a.bucket, key, row.Kind, body)

	if err := u.Exec(cctx); err != nil {
		return true, fmt.Errorf("mark attachment stored: %w", err)
	}

	return true, nil
}

// finish records a failed try: it bumps metadata.attempts and sets the final status, or keeps the row pending while
// attempts are left.
func (a *attachments) finish(ctx context.Context, row *ent.ChatAttachment, f pendingFailure) error {
	md := map[string]any{}
	if len(row.Metadata) > 0 {
		_ = json.Unmarshal(row.Metadata, &md) // a corrupt value is replaced
	}

	attempts := 1
	if v, ok := md["attempts"].(float64); ok && v > 0 {
		attempts = int(v) + 1
	}

	md["attempts"] = attempts

	raw, err := json.Marshal(md)
	if err != nil {
		return fmt.Errorf("marshal attachment metadata: %w", err)
	}

	status := f.status
	if status == attachmentPending && attempts >= maxAttachmentAttempts {
		status = attachmentFailed
	}

	// The old metadata in the condition makes the increment a compare-and-set: of two concurrent tries on the same
	// row only the first counts, the other changes nothing.
	n, err := a.client.ChatAttachment.Update().
		Where(chatattachment.ID(row.ID), chatattachment.Status(attachmentPending), metadataIs(row.Metadata)).
		SetStatus(status).
		SetError(errorText(f.reason)).
		SetMetadata(raw).
		Save(ctx)
	if err != nil {
		return fmt.Errorf("record attachment failure: %w", err)
	}

	if n == 0 {
		return nil // another worker finished this row first
	}

	if status != attachmentPending {
		a.m.AttachmentFailures.Add(ctx, 1)
	}

	log.Warn(ctx, "chat history attachment try failed",
		log.String("attachment_id", row.ID.String()), log.Int("project_id", row.ProjectID),
		log.String("status", status), log.Int("attempts", attempts), log.String("reason", errorText(f.reason)))

	return nil
}

// metadataIs matches rows whose metadata equals raw (jsonb equality), or is NULL when raw is empty.
func metadataIs(raw json.RawMessage) predicate.ChatAttachment {
	return func(s *sql.Selector) {
		col := s.C(chatattachment.FieldMetadata)
		if len(raw) == 0 {
			s.Where(sql.IsNull(col))
			return
		}

		s.Where(sql.P(func(b *sql.Builder) {
			b.WriteString(col).WriteString(" = ").Arg(string(raw)).WriteString("::jsonb")
		}))
	}
}
