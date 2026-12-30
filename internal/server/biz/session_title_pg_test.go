// 职责: 在真实 PostgreSQL 上验证会话标题的存储、沿用、可见性和模型生成流程。
// 关联文件:
//   internal/server/biz/session_title.go
//   internal/server/biz/session_title_model.go
//   internal/server/biz/round_insight_pg_test.go
//   internal/ent/schema/thread.go

package biz

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/authz/identity"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/thread"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/ent/user"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/scopes"
)

func TestThreadTitleColumns(t *testing.T) {
	f := newRoundFixture(t)
	th := f.client.Thread.Create().SetProjectID(f.projA).SetThreadID("columns").SaveX(f.ctx)
	require.Empty(t, th.Title)
	require.Equal(t, thread.TitleSourceNone, th.TitleSource)
	require.Nil(t, th.TitleCheckedAt)

	// The limit counts characters, not bytes.
	require.NoError(t, th.Update().SetTitle(strings.Repeat("长", 120)).Exec(f.ctx))
	require.Error(t, th.Update().SetTitle(strings.Repeat("长", 121)).Exec(f.ctx))
}

const (
	titleCCAgent      = "claude-cli/2.1"
	titleHarnessAgent = "deepseek-harness/1.0"
	titleHarnessBody  = `{"messages":[{"role":"user","content":"Generate the session title from this JSON array of human messages:\n[{\"seq\":8,\"text\":\"检查网络\"}]"}]}`
)

type titleFixture struct {
	*roundFixture
	seq int
}

func newTitleFixture(t *testing.T) *titleFixture {
	f := &titleFixture{roundFixture: newRoundFixture(t)}
	company := f.client.Company.Create().SetName("co").SaveX(f.ctx)
	f.client.Project.Update().SetCompanyID(company.ID).ExecX(f.ctx)

	return f
}

func (f *titleFixture) thread(id string) *ent.Thread {
	return f.client.Thread.Create().SetProjectID(f.projA).SetThreadID(id).SaveX(f.ctx)
}

// ask stores one request on its own trace of the thread. Without a response body the request has no reply.
func (f *titleFixture) ask(th *ent.Thread, kind trace.Kind, c callSpec, response string) *ent.Request {
	f.seq++
	tr := f.client.Trace.Create().SetProjectID(th.ProjectID).SetThreadID(th.ID).SetTraceID(fmt.Sprintf("cc-title-%d", f.seq)).SetKind(kind).SaveX(f.ctx)
	if c.status == "" {
		c.status = request.StatusCompleted
	}
	if c.agent == "" {
		c.agent = titleCCAgent
	}

	c.latency = 100
	req := f.call(th.ProjectID, tr, c)
	if response != "" {
		req = req.Update().SetResponseBody(objects.JSONRawMessage(response)).SaveX(f.ctx)
	}

	return req
}

func titleQuestion(text string) string {
	return fmt.Sprintf(`{"model":"m","messages":[{"role":"user","content":%q}]}`, text)
}

func titleReply(text string) string {
	return fmt.Sprintf(`{"content":[{"type":"text","text":%q}]}`, text)
}

func threadGUID(id int) objects.GUID { return objects.GUID{Type: ent.TypeThread, ID: id} }

func (f *titleFixture) refresh(ctx context.Context, threads ...*ent.Thread) map[int]string {
	f.t.Helper()

	ids := make([]objects.GUID, 0, len(threads))
	for _, th := range threads {
		ids = append(ids, threadGUID(th.ID))
	}

	got, err := f.svc.RefreshSessionTitles(ctx, ids)
	require.NoError(f.t, err)

	out := map[int]string{}
	for _, title := range got {
		out[title.ThreadID.ID] = title.Title
	}

	return out
}

func (f *titleFixture) stored(th *ent.Thread) *ent.Thread { return f.client.Thread.GetX(f.ctx, th.ID) }

// session returns the user session of the thread from the list.
func (f *titleFixture) session(ctx context.Context, th *ent.Thread) *RoundSession {
	f.t.Helper()

	res, err := f.svc.ListRounds(ctx, RoundInsightsInput{StartTime: f.t0.Add(-time.Hour), EndTime: time.Now().Add(24 * time.Hour)})
	require.NoError(f.t, err)

	for _, sess := range res.Sessions {
		if sess.ThreadID != nil && sess.ThreadID.ID == th.ID {
			return sess
		}
	}

	require.Fail(f.t, "session not listed")

	return nil
}

func TestSessionTitle_ReusesLatestClientTitle(t *testing.T) {
	f := newTitleFixture(t)
	th := f.thread("latest")
	f.ask(th, trace.KindUser, callSpec{body: ccTitleRequestBody}, titleReply("旧标题"))
	f.ask(th, trace.KindUser, callSpec{at: time.Second, body: titleQuestion("修复登录超时")}, titleReply("回答，不是标题"))
	f.ask(th, trace.KindUser, callSpec{at: 2 * time.Second, body: ccTitleRequestBody}, titleReply(`{"title":"新标题"}`))
	f.ask(th, trace.KindUser, callSpec{at: 3 * time.Second, body: ccTitleRequestBody, status: request.StatusFailed}, titleReply("失败标题"))

	require.Equal(t, map[int]string{th.ID: "新标题"}, f.refresh(f.ctx, th))
	row := f.stored(th)
	require.Equal(t, "新标题", row.Title)
	require.Equal(t, thread.TitleSourceClient, row.TitleSource)

	sess := f.session(f.ctx, th)
	require.Equal(t, strp("新标题"), sess.Title)
	require.False(t, sess.TitlePending)
}

// A long session pushes its newest title request out of the search window; an older one must not replace it.
func TestSessionTitle_KeepsNewestAfterManyRequests(t *testing.T) {
	f := newTitleFixture(t)
	th := f.thread("renamed")
	at := time.Duration(0)
	add := func(body, reply string) {
		at += time.Second
		f.ask(th, trace.KindUser, callSpec{at: at, body: body}, titleReply(reply))
	}

	add(ccTitleRequestBody, "旧标题")
	for range 6 {
		add(titleQuestion("问题"), "ok")
	}
	add(ccTitleRequestBody, "新标题")
	require.Equal(t, "新标题", f.refresh(f.ctx, th)[th.ID])

	for range sessionTitleNewest {
		add(titleQuestion("问题"), "ok")
	}
	require.Equal(t, "新标题", f.refresh(f.ctx, th)[th.ID])
	require.Equal(t, thread.TitleSourceClient, f.stored(th).TitleSource)

	add(ccTitleRequestBody, "再次改名")
	require.Equal(t, "再次改名", f.refresh(f.ctx, th)[th.ID])
}

func TestSessionTitle_HarnessTitle(t *testing.T) {
	f := newTitleFixture(t)
	th := f.thread("harness")
	f.ask(th, trace.KindAuxiliary, callSpec{agent: titleHarnessAgent, body: titleHarnessBody}, titleReply("网络检查"))
	// The title is requested once at the start; many later requests must not hide it.
	for i := range 30 {
		f.ask(th, trace.KindUser, callSpec{at: time.Duration(i+1) * time.Second, agent: titleHarnessAgent, body: titleQuestion("检查网络")}, titleReply("ok"))
	}

	require.Equal(t, "网络检查", f.refresh(f.ctx, th)[th.ID])
}

func TestSessionTitle_ClientTitleIsSanitized(t *testing.T) {
	f := newTitleFixture(t)
	th := f.thread("sanitize")
	f.ask(th, trace.KindUser, callSpec{body: ccTitleRequestBody}, titleReply("<b>登录</b>\n"+strings.Repeat("长", 200)))

	title := f.refresh(f.ctx, th)[th.ID]
	require.True(t, strings.HasPrefix(title, "登录 长"), title)
	require.LessOrEqual(t, len([]rune(title)), 120)
}

func TestSessionTitle_PendingAfterNewActivity(t *testing.T) {
	f := newTitleFixture(t)
	th := f.thread("activity")
	f.ask(th, trace.KindUser, callSpec{body: ccTitleRequestBody}, titleReply("旧标题"))
	require.True(t, f.session(f.ctx, th).TitlePending)
	f.refresh(f.ctx, th)

	f.ask(th, trace.KindUser, callSpec{at: time.Since(f.t0) + time.Minute, body: ccTitleRequestBody}, titleReply("新标题"))

	sess := f.session(f.ctx, th)
	require.Equal(t, strp("旧标题"), sess.Title)
	require.True(t, sess.TitlePending)
	require.Equal(t, "新标题", f.refresh(f.ctx, th)[th.ID])
}

func TestSessionTitle_ModelTitleKept(t *testing.T) {
	f := newTitleFixture(t)
	th := f.thread("kept")
	f.ask(th, trace.KindUser, callSpec{body: titleQuestion("修复登录超时")}, "")
	th.Update().SetTitle("登录超时").SetTitleSource(thread.TitleSourceModel).ExecX(f.ctx)

	require.Equal(t, "登录超时", f.refresh(f.ctx, th)[th.ID])
	row := f.stored(th)
	require.Equal(t, thread.TitleSourceModel, row.TitleSource)
	require.NotNil(t, row.TitleCheckedAt)
}

// member returns the real context of a department member who may read only their own requests.
func (f *titleFixture) member(email string) (*ent.User, context.Context) {
	company := f.client.Project.GetX(f.ctx, f.projA).CompanyID
	u := f.client.User.Create().SetEmail(email).SetPassword("x").SetStatus(user.StatusActivated).SetCompanyID(company).SaveX(f.ctx)
	f.client.UserProject.Create().SetUserID(u.ID).SetProjectID(f.projA).SetScopes([]string{string(scopes.ScopeReadRequests)}).SaveX(f.ctx)
	u = f.client.User.Query().Where(user.IDEQ(u.ID)).WithRoles().WithProjectUsers().OnlyX(f.ctx)

	ctx := authz.NewUserContext(ent.NewContext(context.Background(), f.client), u.ID)
	ctx = contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: company})

	return u, contexts.WithUser(contexts.WithProjectID(ctx, f.projA), u)
}

func TestSessionTitle_SecondMemberHidesTitle(t *testing.T) {
	f := newTitleFixture(t)
	a, ctxA := f.member("a@dept.test")
	b, ctxB := f.member("b@dept.test")
	th := f.thread("shared")
	f.ask(th, trace.KindUser, callSpec{userID: a.ID, body: ccTitleRequestBody}, titleReply("甲的标题"))
	require.Equal(t, "甲的标题", f.refresh(ctxA, th)[th.ID])
	require.Equal(t, strp("甲的标题"), f.session(ctxA, th).Title)

	f.ask(th, trace.KindUser, callSpec{at: time.Second, userID: b.ID, body: titleQuestion("乙的问题")}, "")
	for _, ctx := range []context.Context{f.ctx, ctxA, ctxB} {
		sess := f.session(ctx, th)
		require.Nil(t, sess.Title)
		require.False(t, sess.TitlePending)
		require.Empty(t, f.refresh(ctx, th))
	}
}

func TestSessionTitle_Unauthorized(t *testing.T) {
	f := newTitleFixture(t)
	a, _ := f.member("a@dept.test")
	_, ctxB := f.member("b@dept.test")
	th := f.thread("private")
	f.ask(th, trace.KindUser, callSpec{userID: a.ID, body: ccTitleRequestBody}, titleReply("甲的标题"))
	other := f.client.Thread.Create().SetProjectID(f.projB).SetThreadID("other").SaveX(f.ctx)
	f.ask(other, trace.KindUser, callSpec{body: ccTitleRequestBody}, titleReply("别的部门"))

	require.Empty(t, f.refresh(ctxB, th))
	require.Empty(t, f.refresh(f.ctx, other))
	require.Nil(t, f.stored(th).TitleCheckedAt)
	require.Nil(t, f.stored(other).TitleCheckedAt)

	// Stored titles stay private too.
	th.Update().SetTitle("甲的标题").ExecX(f.ctx)
	require.Empty(t, f.refresh(ctxB, th))
}

func TestSessionTitle_ReadOnlyViewers(t *testing.T) {
	f := newTitleFixture(t)
	titled, untitled := f.thread("titled"), f.thread("untitled")
	f.ask(titled, trace.KindUser, callSpec{body: titleQuestion("修复登录超时")}, "")
	f.ask(untitled, trace.KindUser, callSpec{body: ccTitleRequestBody}, titleReply("客户端标题"))
	titled.Update().SetTitle("已有标题").SetTitleSource(thread.TitleSourceClient).ExecX(f.ctx)

	company := f.client.Project.GetX(f.ctx, f.projA).CompanyID
	view := &ent.User{ID: 1, CompanyID: company, IsOwner: true}
	base, err := identity.WithPrincipal(ent.NewContext(context.Background(), f.client), identity.Principal{Type: identity.PrincipalTypeUser, UserID: &view.ID})
	require.NoError(t, err)
	plugin, err := identity.Delegate(base, view.ID, 5, []string{string(scopes.ScopeReadRequests)}, view)
	require.NoError(t, err)
	plugin = contexts.WithProjectID(contexts.WithCompany(plugin, contexts.CompanyScope{CompanyID: company}), f.projA)

	for name, ctx := range map[string]context.Context{
		"foreign admin": contexts.WithCompany(f.ctx, contexts.CompanyScope{CompanyID: company, Foreign: true}),
		"plugin":        plugin,
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, strp("已有标题"), f.session(ctx, titled).Title)
			require.False(t, f.session(ctx, titled).TitlePending)
			require.False(t, f.session(ctx, untitled).TitlePending)
			require.Equal(t, map[int]string{titled.ID: "已有标题"}, f.refresh(ctx, titled, untitled))
			require.Nil(t, f.stored(titled).TitleCheckedAt)
			require.Empty(t, f.stored(untitled).Title)
		})
	}
}

func TestSessionTitle_AuxiliaryAndNoThread(t *testing.T) {
	f := newTitleFixture(t)
	th := f.thread("subagent")
	th.Update().SetTitle("主会话").ExecX(f.ctx)
	f.ask(th, trace.KindAuxiliary, callSpec{body: titleQuestion("子任务")}, "")
	f.call(f.projA, f.trace(f.projA, "loose", trace.KindUser), callSpec{status: request.StatusCompleted, latency: 1})

	res, err := f.svc.ListRounds(f.ctx, f.window())
	require.NoError(t, err)
	require.Len(t, res.Sessions, 2)
	for _, sess := range res.Sessions {
		require.Nil(t, sess.ThreadID)
		require.Nil(t, sess.Title)
		require.False(t, sess.TitlePending)
	}
}

func TestSessionTitle_Limit(t *testing.T) {
	f := newTitleFixture(t)
	ids := make([]objects.GUID, 26)
	for i := range ids {
		ids[i] = threadGUID(i + 1)
	}

	_, err := f.svc.RefreshSessionTitles(f.ctx, ids)
	require.ErrorContains(t, err, "25")

	got, err := f.svc.RefreshSessionTitles(f.ctx, nil)
	require.NoError(t, err)
	require.Empty(t, got)
}
