// 职责: 验证历史导入的事务、重复与增量导入、用户部门隔离及不污染调用统计。
// 关联文件:
//
//	internal/server/biz/codex_session_import.go
//	internal/server/biz/codex_session_parser_test.go
package biz

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/enttest"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/stretchr/testify/require"
)

func TestCodexArchiveImport(t *testing.T) {
	db := enttest.NewEntClient(t, "sqlite3", "file:codex_import?mode=memory&cache=shared&_fk=0")
	defer db.Close()
	seed := authz.WithTestBypass(ent.NewContext(context.Background(), db))
	company := db.Company.Create().SetName("Codex test").SaveX(seed)
	seed = contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: company.ID})
	proj := db.Project.Create().SetName("archive").SaveX(seed)
	otherCompany := db.Company.Create().SetName("Other company").SaveX(seed)
	otherSeed := contexts.WithCompany(authz.WithTestBypass(context.Background()), contexts.CompanyScope{CompanyID: otherCompany.ID})
	otherProj := db.Project.Create().SetName("foreign").SaveX(otherSeed)
	newContext := func(email string) context.Context {
		u := db.User.Create().SetEmail(email).SetPassword("x").SaveX(seed)
		db.UserProject.Create().SetUserID(u.ID).SetProjectID(proj.ID).SetScopes([]string{"read_requests", "write_requests"}).SaveX(seed)
		u = db.User.Query().Where(user.IDEQ(u.ID)).WithProjectUsers().WithRoles().OnlyX(seed)
		ctx := authz.NewUserContext(context.Background(), u.ID)
		ctx = contexts.WithUser(ctx, u)
		ctx = contexts.WithProjectID(ctx, proj.ID)
		return contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: company.ID})
	}
	ctx := newContext("codex-a@example.invalid")
	ctxB := newContext("codex-b@example.invalid")
	t.Run("Claude provider isolation and idempotence", func(t *testing.T) {
		svc := NewCodexSessionImportService(db)
		p, e := svc.Preview(ctx, []byte(claudeArchiveFixture))
		require.NoError(t, e)
		require.Equal(t, "claude_code", p.Provider)
		require.Equal(t, "new", p.Status)
		r, e := svc.Import(ctx, []byte(claudeArchiveFixture))
		require.NoError(t, e)
		require.Equal(t, 3, r.Added)
		duplicate, e := svc.Import(ctx, []byte(claudeArchiveFixture))
		require.NoError(t, e)
		require.Zero(t, duplicate.Added)
		branch := claudeArchiveFixture + `{"type":"assistant","sessionId":"synthetic-session","uuid":"a2","parentUuid":"u1","timestamp":"2026-12-08T01:00:03Z","message":{"role":"assistant","content":"alternate"}}` + "\n"
		p, e = svc.Preview(ctx, []byte(branch))
		require.NoError(t, e)
		require.Equal(t, "append", p.Status)
		appended, e := svc.Import(ctx, []byte(branch))
		require.NoError(t, e)
		require.Equal(t, 1, appended.Added)
		_, e = svc.Import(ctx, []byte(claudeArchiveFixture))
		require.NoError(t, e)
		msgs, e := svc.Messages(ctx, r.ConversationID, 0)
		require.NoError(t, e)
		require.Equal(t, msgs[0].ID, *msgs[1].ParentMessageID)
		require.Len(t, msgs, 4)
		require.Equal(t, msgs[0].ID, *msgs[3].ParentMessageID)
		_, e = svc.Import(ctx, []byte(strings.ReplaceAll(claudeArchiveFixture, "hello", "changed")))
		require.ErrorIs(t, e, ErrCodexArchiveConflict)
		_, e = svc.Messages(ctxB, r.ConversationID, 0)
		require.True(t, ent.IsNotFound(e))
		codex, e := svc.Import(ctx, []byte(codexArchiveFixture))
		require.NoError(t, e)
		require.NotEqual(t, r.ConversationID, codex.ConversationID)
		require.Equal(t, 2, db.ChatConversation.Query().CountX(seed))
		require.Zero(t, db.Request.Query().CountX(seed))
		require.Zero(t, db.UsageLog.Query().CountX(seed))
		require.Zero(t, db.ChatLLMRequest.Query().CountX(seed))
		// Keep the existing fixture's exact count assertions independent.
		db.ChatMessage.Delete().ExecX(seed)
		db.ChatConversation.Delete().ExecX(seed)
	})
	service := NewCodexSessionImportService(db)
	preview, err := service.Preview(ctx, []byte(codexArchiveFixture))
	require.NoError(t, err)
	require.Equal(t, "new", preview.Status)
	require.Zero(t, db.ChatConversation.Query().CountX(seed))
	first, err := service.Import(ctx, []byte(codexArchiveFixture))
	require.NoError(t, err)
	require.Equal(t, 4, first.Added)
	duplicate, err := service.Import(ctx, []byte(codexArchiveFixture))
	require.NoError(t, err)
	require.Equal(t, 0, duplicate.Added)
	require.Equal(t, 4, duplicate.Existing)
	preview, err = service.Preview(ctx, []byte(codexArchiveFixture))
	require.NoError(t, err)
	require.Equal(t, "existing", preview.Status)
	preview, err = service.Preview(ctx, []byte(strings.ReplaceAll(codexArchiveFixture, "hello", "different")))
	require.NoError(t, err)
	require.Equal(t, "conflict", preview.Status)
	appended := codexArchiveFixture + `{"timestamp":"2026-12-08T01:00:05Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"next"}]}}` + "\n"
	next, err := service.Import(ctx, []byte(appended))
	require.NoError(t, err)
	require.Equal(t, 1, next.Added)
	_, err = service.Import(ctx, []byte(strings.Replace(codexArchiveFixture, "hello", "changed", -1)))
	require.ErrorIs(t, err, ErrCodexArchiveConflict)
	_, err = service.Import(ctx, []byte(appended+"{"))
	require.Error(t, err)
	messages, err := service.Messages(ctx, first.ConversationID, 0)
	require.NoError(t, err)
	require.Len(t, messages, 5)
	require.Nil(t, messages[0].ParentMessageID)
	require.Equal(t, messages[0].ID, *messages[1].ParentMessageID)
	rows, err := service.List(ctxB, 0)
	require.NoError(t, err)
	require.Empty(t, rows)
	_, err = service.Messages(ctxB, first.ConversationID, 0)
	require.True(t, ent.IsNotFound(err))
	// Project setters mutate the request container; isolate this denied request.
	foreign := contexts.WithProjectID(contexts.ForkRequest(ctx), otherProj.ID)
	_, err = service.Import(foreign, []byte(codexArchiveFixture))
	require.ErrorIs(t, err, ErrCodexArchiveDenied)
	_, err = service.List(context.Background(), 0)
	require.ErrorIs(t, err, ErrCodexArchiveDenied)
	independent, err := service.Import(ctxB, []byte(codexArchiveFixture))
	require.NoError(t, err)
	require.NotEqual(t, first.ConversationID, independent.ConversationID)
	require.Zero(t, db.Request.Query().CountX(seed))
	require.Zero(t, db.UsageLog.Query().CountX(seed))
	require.Zero(t, db.ChatLLMRequest.Query().CountX(seed))
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := service.Import(ctx, []byte(appended))
			if e == nil && r.Added != 0 {
				e = fmt.Errorf("unexpected duplicate %d", r.Added)
			}
			errs <- e
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		require.NoError(t, e)
	}
	require.Equal(t, 9, db.ChatMessage.Query().CountX(seed))

	// Existing imports must display a corrected title without reimporting or changing stored messages.
	contextFixture := strings.ReplaceAll(codexArchiveFixture, "synthetic-session", "context-title-session")
	contextFixture = strings.ReplaceAll(contextFixture, "hello", "<environment_context>cwd=C:/repo</environment_context>")
	contextFixture += `{"timestamp":"2026-12-08T01:00:05Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Fix the actual bug"}]}}` + "\n"
	contextImport, err := service.Import(ctx, []byte(contextFixture))
	require.NoError(t, err)
	db.ChatConversation.UpdateOneID(contextImport.ConversationID).SetTitle("<environment_context>legacy title").SaveX(seed)
	rows, err = service.List(ctx, 0)
	require.NoError(t, err)
	found := false
	for _, row := range rows {
		if row.ID == contextImport.ConversationID {
			require.Equal(t, "Fix the actual bug", *row.Title)
			found = true
		}
	}
	require.True(t, found)
	stored := db.ChatConversation.GetX(seed, contextImport.ConversationID)
	require.Equal(t, "<environment_context>legacy title", *stored.Title)
	preserved, err := service.Messages(ctx, contextImport.ConversationID, 0)
	require.NoError(t, err)
	require.Equal(t, "<environment_context>cwd=C:/repo</environment_context>", preserved[0].ContentText)
	// Enrich a legacy import without adding messages; source filters run before pagination.
	enriched := strings.Replace(codexArchiveFixture, `"cli_version":"0.174"`, `"cli_version":"0.174","source":"vscode","originator":"Codex Desktop"`, 1)
	r, err := service.Import(ctx, []byte(enriched))
	require.NoError(t, err)
	require.Zero(t, r.Added)
	rows, err = service.ListFiltered(ctx, 0, "desktop", false)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, first.ConversationID, rows[0].ID)
	rows, err = service.ListFiltered(ctx, 0, "exec", false)
	require.NoError(t, err)
	require.Empty(t, rows)
	metadata := `{"source":"codex_import","session_id":"synthetic-session","session_category":"desktop","test_data":true}`
	db.ChatConversation.UpdateOneID(first.ConversationID).SetMetadata([]byte(metadata)).SaveX(seed)
	rows, err = service.ListFiltered(ctx, 0, "desktop", false)
	require.NoError(t, err)
	require.Empty(t, rows)
	rows, err = service.ListFiltered(ctx, 0, "desktop", true)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	_, err = service.Preview(ctxB, []byte(enriched))
	require.NoError(t, err)
	_, err = service.Preview(context.Background(), []byte(enriched))
	require.ErrorIs(t, err, ErrCodexArchiveDenied)
}
