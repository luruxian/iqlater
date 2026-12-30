// 职责: 读取、检查和保存会话标题，优先沿用客户端自己生成的标题。
// 关联文件:
//   internal/server/biz/round_insight.go
//   internal/server/biz/session_title_model.go
//   internal/tracing/clientsession/title.go
//   internal/ent/schema/thread.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
//   .agents/rules/logging.md
// 注意事项:
//   线程有多个成员时不返回也不生成标题，否则会把一个成员的提问泄露给另一个成员。
//   成员数必须以系统身份统计：成员只能看到自己的请求，用自己的权限永远数出 1 人。
//   以系统身份读写之前，必须先用调用者的权限确认能看到该线程的请求。
//   title_checked_at 记录检查开始的时间，检查期间到达的新请求下次仍会被检查。
//   日志不得包含首问、标题或模型返回内容。

package biz

import (
	"context"
	"fmt"
	"time"

	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/authz/identity"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/thread"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/xerrors"
	"github.com/looplj/axonhub/internal/tracing/clientsession"
)

const (
	sessionTitleMaxThreads = 25
	sessionTitleMaxRunes   = 120
	// A client renames a session as it grows, so the newest title request wins. Harness asks only once at the start.
	sessionTitleNewest = 20
	sessionTitleOldest = 5
)

// SessionTitle is the stored title of one thread.
type SessionTitle struct {
	ThreadID objects.GUID
	Title    string
}

// canRefreshTitles is false for viewers who may not write to the company or spend its money.
func canRefreshTitles(ctx context.Context) bool {
	return !contexts.IsForeignCompanyView(ctx) && !identity.IsPlugin(ctx)
}

// attachTitles fills the title fields of user sessions. The sessions were built from requests the caller can see.
func (s *RoundInsightService) attachTitles(ctx context.Context, client *ent.Client, projectID int, sessions []*RoundSession) error {
	var ids []int
	for _, sess := range sessions {
		if sess.ThreadID != nil {
			ids = append(ids, sess.ThreadID.ID)
		}
	}

	threads, _, err := s.titleThreads(ctx, client, projectID, lo.Uniq(ids))
	if err != nil {
		return err
	}

	writable := canRefreshTitles(ctx)

	for _, sess := range sessions {
		if sess.ThreadID == nil {
			continue
		}

		th := threads[sess.ThreadID.ID]
		if th == nil {
			continue
		}

		if th.Title != "" {
			sess.Title = &th.Title
		}

		sess.TitlePending = writable && (th.TitleCheckedAt == nil || sess.EndedAt.After(*th.TitleCheckedAt))
	}

	return nil
}

// titleThreads loads the title columns of the threads used by exactly one member, and that member's user ID, which is 0
// when unknown. Callers authorize the threads first.
func (s *RoundInsightService) titleThreads(ctx context.Context, client *ent.Client, projectID int, ids []int) (map[int]*ent.Thread, map[int]int, error) {
	if len(ids) == 0 {
		return nil, nil, nil
	}

	owners := make(map[int]int, len(ids))

	threads, err := authz.RunAsHost(ctx, client, "session-title-threads", func(host context.Context) (map[int]*ent.Thread, error) {
		rows, err := client.Thread.Query().Where(thread.IDIn(ids...), thread.ProjectIDEQ(projectID)).
			Select(thread.FieldID, thread.FieldTitle, thread.FieldTitleSource, thread.FieldTitleCheckedAt).All(host)
		if err != nil {
			return nil, fmt.Errorf("failed to query session titles: %w", err)
		}

		members, err := s.threadMembers(host, client, projectID, ids)
		if err != nil {
			return nil, err
		}

		out := make(map[int]*ent.Thread, len(rows))
		for _, th := range rows {
			if len(members[th.ID]) == 1 {
				out[th.ID], owners[th.ID] = th, members[th.ID][0]
			}
		}

		return out, nil
	})

	return threads, owners, err
}

// threadMembers lists the user IDs with requests in each thread; 0 stands for unknown senders. Host context only.
func (s *RoundInsightService) threadMembers(host context.Context, client *ent.Client, projectID int, threadIDs []int) (map[int][]int, error) {
	traces, err := client.Trace.Query().Where(trace.ThreadIDIn(threadIDs...), trace.ProjectIDEQ(projectID)).
		Select(trace.FieldID, trace.FieldThreadID).All(host)
	if err != nil {
		return nil, fmt.Errorf("failed to query session traces: %w", err)
	}

	threadOf := make(map[int]int, len(traces))
	for _, tr := range traces {
		threadOf[tr.ID] = tr.ThreadID
	}

	type sender struct {
		TraceID  int  `sql:"trace_id"`
		UserID   *int `sql:"user_id"`
		APIKeyID *int `sql:"api_key_id"`
	}

	var senders []sender

	for _, chunk := range chunkInts(lo.Keys(threadOf), roundInsightChunk) {
		var rows []sender

		err := client.Request.Query().Where(request.TraceIDIn(chunk...), request.ProjectIDEQ(projectID)).
			GroupBy(request.FieldTraceID, request.FieldUserID, request.FieldAPIKeyID).Scan(host, &rows)
		if err != nil {
			return nil, fmt.Errorf("failed to query session members: %w", err)
		}

		senders = append(senders, rows...)
	}

	// Old requests carry only the key; its creator is the member, as in the list.
	var keys []int
	for _, row := range senders {
		if row.UserID == nil && row.APIKeyID != nil {
			keys = append(keys, *row.APIKeyID)
		}
	}

	owners, err := s.loadAPIKeyOwners(host, client, lo.Uniq(keys))
	if err != nil {
		return nil, err
	}

	members := make(map[int][]int, len(threadIDs))

	for _, row := range senders {
		member := lo.FromPtr(row.UserID)
		if row.UserID == nil {
			member = owners[lo.FromPtr(row.APIKeyID)]
		}

		if id := threadOf[row.TraceID]; !lo.Contains(members[id], member) {
			members[id] = append(members[id], member)
		}
	}

	return members, nil
}

// RefreshSessionTitles looks for titles of the given threads and returns those that have one.
// Threads the caller cannot see, or that several members use, are left out.
func (s *RoundInsightService) RefreshSessionTitles(ctx context.Context, threadIDs []objects.GUID) ([]*SessionTitle, error) {
	client := s.entFromContext(ctx)
	if client == nil {
		return nil, fmt.Errorf("ent client not found in context")
	}

	projectID, ok := contexts.GetProjectID(ctx)
	if !ok {
		return nil, xerrors.ValidationError("project is required")
	}

	if len(threadIDs) > sessionTitleMaxThreads {
		return nil, xerrors.ValidationError(fmt.Sprintf("at most %d sessions can be refreshed at once", sessionTitleMaxThreads))
	}

	checkedAt := time.Now()

	var ids []int
	for _, id := range lo.Uniq(threadIDs) {
		if id.Type != ent.TypeThread {
			continue
		}

		visible, err := client.Request.Query().
			Where(request.ProjectIDEQ(projectID), request.HasTraceWith(trace.ThreadIDEQ(id.ID))).Exist(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to check session access: %w", err)
		}

		if visible {
			ids = append(ids, id.ID)
		}
	}

	threads, _, err := s.titleThreads(ctx, client, projectID, ids)
	if err != nil {
		return nil, err
	}

	var (
		titles   = make(map[int]string, len(threads))
		untitled []int
	)

	for _, id := range ids {
		th := threads[id]
		if th == nil {
			continue
		}

		titles[id] = th.Title

		if !canRefreshTitles(ctx) {
			continue
		}

		title, err := s.clientTitle(ctx, client, projectID, id, th.Title == "")
		if err != nil {
			return nil, err
		}

		source := thread.TitleSourceClient
		if title == "" {
			title, source = th.Title, th.TitleSource
		}

		if title == "" {
			untitled = append(untitled, id)
			continue
		}

		if err := s.saveTitle(ctx, projectID, id, title, source, checkedAt); err != nil {
			return nil, err
		}

		titles[id] = title
	}

	if len(untitled) > 0 {
		// Keep a result that is already paid for when the person leaves the page.
		for id, title := range s.generateTitles(context.WithoutCancel(ctx), client, projectID, untitled, checkedAt) {
			titles[id] = title
		}
	}

	out := make([]*SessionTitle, 0, len(ids))
	for _, id := range ids {
		if titles[id] != "" {
			out = append(out, &SessionTitle{ThreadID: objects.GUID{Type: ent.TypeThread, ID: id}, Title: titles[id]})
		}
	}

	return out, nil
}

// clientTitle returns the newest title a client generated for the thread, or "". Without a stored title it also looks at
// the start of the thread. With one it must not: the stored title may be newer than what is found there.
func (s *RoundInsightService) clientTitle(ctx context.Context, client *ent.Client, projectID, threadID int, untitled bool) (string, error) {
	return authz.RunAsHost(ctx, client, "session-client-title", func(host context.Context) (string, error) {
		load := func(order request.OrderOption, limit int) ([]*ent.Request, error) {
			// Title requests are small. Chunked bodies are whole conversations.
			return client.Request.Query().
				Where(
					request.ProjectIDEQ(projectID), request.HasTraceWith(trace.ThreadIDEQ(threadID)),
					request.StatusEQ(request.StatusCompleted), request.RequestBodyChunkedEQ(false),
					request.Or(
						request.UserAgentContainsFold("claude-cli"), request.UserAgentContainsFold("claude-code"),
						request.UserAgentContainsFold("deepseek-harness"),
					),
				).
				Select(
					request.FieldID, request.FieldProjectID, request.FieldStatus, request.FieldRequestBody,
					request.FieldRequestBodyChunked, request.FieldResponseBody, request.FieldDataStorageID,
				).
				Order(order).Limit(limit).All(host)
		}

		newest, err := load(ent.Desc(request.FieldID), sessionTitleNewest)
		if err != nil {
			return "", fmt.Errorf("failed to query title requests: %w", err)
		}

		rows := newest

		if untitled && len(newest) == sessionTitleNewest {
			oldest, err := load(ent.Asc(request.FieldID), sessionTitleOldest)
			if err != nil {
				return "", fmt.Errorf("failed to query title requests: %w", err)
			}

			rows = append(rows, lo.Reverse(oldest)...)
		}

		for _, r := range rows {
			body, err := s.requestService.LoadRequestBody(host, r)
			if err != nil || !clientsession.IsTitleRequest(body) {
				continue
			}

			response, err := s.requestService.LoadResponseBody(host, r)
			if err != nil {
				continue
			}

			if raw, ok := clientsession.TitleFromResponse(response); ok {
				if title := riAISanitizeText(raw, sessionTitleMaxRunes); title != "" {
					return title, nil
				}
			}
		}

		return "", nil
	})
}

// saveTitle stores the outcome of a check that started at checkedAt. An empty title records that none is needed.
func (s *RoundInsightService) saveTitle(ctx context.Context, projectID, threadID int, title string, source thread.TitleSource, checkedAt time.Time) error {
	client := s.entFromContext(ctx)

	_, err := authz.RunAsHost(ctx, client, "session-title-save", func(host context.Context) (int, error) {
		return client.Thread.Update().Where(thread.IDEQ(threadID), thread.ProjectIDEQ(projectID)).
			SetTitle(title).SetTitleSource(source).SetTitleCheckedAt(checkedAt).Save(host)
	})
	if err != nil {
		return fmt.Errorf("failed to save session title: %w", err)
	}

	return nil
}
