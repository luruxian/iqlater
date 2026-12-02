// 职责: 验证 chat_* 七张表的公司隔离和公司内读取范围：成员只读自己的、部门 owner 读本部门、
//       公司管理员读本公司、API Key 读 Key 所属部门、平台管理员进入别家公司只读，写入只给系统身份；
//       同公司另一个部门的履历对本部门成员、owner 和 Key 不可见（反目标 2）。
// 关联文件:
//   internal/server/chathistory/pg_helper_test.go
//   internal/ent/schema/chat_conversation.go
//   internal/scopes/rule_user_project_scope_requests.go
//   internal/server/company_isolation_test.go
// 注意事项:
//   主体上下文按管理端中间件的方式构造：用户要预加载 ProjectUsers/Roles 和 Edges.Company，
//   否则 userIsProjectOwner、平台公司判定都会按"无权限"处理。

package chathistory

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/privacy"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
	"github.com/looplj/axonhub/internal/ent/user"
)

// historyRows holds the IDs of one full set of chat history rows.
type historyRows struct {
	Conversation   uuid.UUID
	Message        uuid.UUID
	Attachment     uuid.UUID
	LLMRequest     uuid.UUID
	LLMAttempt     uuid.UUID
	Classification uuid.UUID
	Feedback       uuid.UUID
}

// systemCtx is the context the history worker writes with: system bypass plus the event's company.
func systemCtx(client *ent.Client, co *ent.Company) context.Context {
	ctx := contexts.WithCompany(ent.NewContext(context.Background(), client), contexts.CompanyScope{CompanyID: co.ID})
	return authz.WithSystemBypass(ctx, "chat-history-test")
}

// writeHistory stores one row in every chat history table for u in project p, as the worker does.
func writeHistory(t *testing.T, client *ent.Client, co *ent.Company, p *ent.Project, u *ent.User) historyRows {
	t.Helper()

	ctx := systemCtx(client, co)
	newID := func() uuid.UUID { return uuid.Must(uuid.NewV7()) }

	var r historyRows

	r.Conversation = client.ChatConversation.Create().SetID(newID()).
		SetProjectID(p.ID).SetUserID(u.ID).SaveX(ctx).ID
	r.Message = client.ChatMessage.Create().SetID(newID()).
		SetConversationID(r.Conversation).SetProjectID(p.ID).SetSequence(1).SetRole("user").
		SetContent(json.RawMessage(`[{"type":"text","text":"hi"}]`)).SetContentText("hi").
		SetContentHash(hash64()).SetPrefixHash(hash64()).
		SaveX(ctx).ID
	r.Attachment = client.ChatAttachment.Create().SetID(newID()).
		SetProjectID(p.ID).SetMessageID(r.Message).SetPartIndex(0).SetKind("image").SetDirection("input").
		SaveX(ctx).ID
	r.LLMRequest = client.ChatLLMRequest.Create().SetID(newID()).
		SetProjectID(p.ID).SetUserID(u.ID).SetConversationID(r.Conversation).SetInputMessageID(r.Message).
		SetSource("api").SetStatus("completed").SaveX(ctx).ID
	r.LLMAttempt = client.ChatLLMAttempt.Create().SetID(newID()).
		SetProjectID(p.ID).SetLlmRequestID(r.LLMRequest).SetAttemptNumber(1).SetStatus("completed").
		SaveX(ctx).ID
	r.Classification = client.ChatClassification.Create().SetID(newID()).
		SetProjectID(p.ID).SetLlmRequestID(r.LLMRequest).SetStage("pre").SaveX(ctx).ID
	r.Feedback = client.ChatFeedback.Create().SetID(newID()).
		SetProjectID(p.ID).SetMessageID(r.Message).SetLlmRequestID(r.LLMRequest).SetUserID(u.ID).
		SetSource("user").SaveX(ctx).ID

	return r
}

// hash64 returns a random 64-character hex string shaped like a SHA-256 digest.
func hash64() string {
	a, b := uuid.New(), uuid.New()
	return hex.EncodeToString(a[:]) + hex.EncodeToString(b[:])
}

// loadUser loads u the way the admin middleware does: memberships, roles and company.
func loadUser(t *testing.T, client *ent.Client, u *ent.User, co *ent.Company) *ent.User {
	t.Helper()

	seed := contexts.WithCompany(authz.WithTestBypass(ent.NewContext(context.Background(), client)),
		contexts.CompanyScope{CompanyID: co.ID})
	loaded := client.User.Query().Where(user.ID(u.ID)).WithProjectUsers().WithRoles().OnlyX(seed)
	loaded.Edges.Company = co

	return loaded
}

// userCtx is a direct user request in company scope; projectID is the X-Project-ID header, 0 for none.
func userCtx(t *testing.T, client *ent.Client, u *ent.User, home *ent.Company, scope contexts.CompanyScope, projectID int) context.Context {
	t.Helper()

	loaded := loadUser(t, client, u, home)
	ctx := contexts.WithUser(ent.NewContext(context.Background(), client), loaded)
	ctx, err := authz.WithPrincipal(ctx, authz.Principal{Type: authz.PrincipalTypeUser, UserID: &loaded.ID})
	require.NoError(t, err)
	ctx = contexts.WithCompany(ctx, scope)

	if projectID != 0 {
		ctx = contexts.WithProjectID(ctx, projectID)
	}

	return ctx
}

// apiKeyCtx is a request authenticated by key, built like the API key middleware.
func apiKeyCtx(t *testing.T, client *ent.Client, tn tenant) context.Context {
	t.Helper()

	ctx := contexts.WithAPIKey(ent.NewContext(context.Background(), client), tn.APIKey)
	ctx = contexts.WithProjectID(ctx, tn.APIKey.ProjectID)
	ctx = contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: tn.Company.ID})

	return authz.NewAPIKeyContext(ctx, tn.APIKey.ID, tn.APIKey.ProjectID)
}

// visibleRows queries all seven tables in ctx and returns, per table, the visible IDs.
func visibleRows(t *testing.T, client *ent.Client, ctx context.Context) map[string][]uuid.UUID {
	t.Helper()

	out := map[string][]uuid.UUID{}
	var err error

	out["conversation"], err = client.ChatConversation.Query().IDs(ctx)
	require.NoError(t, err, "conversation")
	out["message"], err = client.ChatMessage.Query().IDs(ctx)
	require.NoError(t, err, "message")
	out["attachment"], err = client.ChatAttachment.Query().IDs(ctx)
	require.NoError(t, err, "attachment")
	out["llm_request"], err = client.ChatLLMRequest.Query().IDs(ctx)
	require.NoError(t, err, "llm_request")
	out["llm_attempt"], err = client.ChatLLMAttempt.Query().IDs(ctx)
	require.NoError(t, err, "llm_attempt")
	out["classification"], err = client.ChatClassification.Query().IDs(ctx)
	require.NoError(t, err, "classification")
	out["feedback"], err = client.ChatFeedback.Query().IDs(ctx)
	require.NoError(t, err, "feedback")

	return out
}

func (r historyRows) byTable() map[string]uuid.UUID {
	return map[string]uuid.UUID{
		"conversation":   r.Conversation,
		"message":        r.Message,
		"attachment":     r.Attachment,
		"llm_request":    r.LLMRequest,
		"llm_attempt":    r.LLMAttempt,
		"classification": r.Classification,
		"feedback":       r.Feedback,
	}
}

// requireVisible asserts that, in every table, exactly the rows of want are visible.
func requireVisible(t *testing.T, got map[string][]uuid.UUID, who string, want ...historyRows) {
	t.Helper()

	for table := range (historyRows{}).byTable() {
		var expected []uuid.UUID
		for _, w := range want {
			expected = append(expected, w.byTable()[table])
		}

		require.ElementsMatch(t, expected, got[table], "%s: rows of %s", who, table)
	}
}

func TestChatHistoryCompanyIsolation(t *testing.T) {
	client := newPGClient(t)
	ts := seedTenants(t, client)

	rowsA := writeHistory(t, client, ts.A.Company, ts.A.Project, ts.A.Member)
	rowsB := writeHistory(t, client, ts.B.Company, ts.B.Project, ts.B.Member)

	scopeA := contexts.CompanyScope{CompanyID: ts.A.Company.ID}
	principals := map[string]context.Context{
		"member":        userCtx(t, client, ts.A.Member, ts.A.Company, scopeA, ts.A.Project.ID),
		"dept owner":    userCtx(t, client, ts.A.DeptOwner, ts.A.Company, scopeA, ts.A.Project.ID),
		"company admin": userCtx(t, client, ts.A.Admin, ts.A.Company, scopeA, 0),
		"api key":       apiKeyCtx(t, client, ts.A),
	}

	for who, ctx := range principals {
		t.Run(who, func(t *testing.T) {
			got := visibleRows(t, client, ctx)
			requireVisible(t, got, who, rowsA)

			for table, id := range rowsB.byTable() {
				require.NotContains(t, got[table], id, "%s sees company B %s", who, table)
			}
		})
	}

	// The B rows are still there: an empty result above is isolation, not missing data.
	requireVisible(t, visibleRows(t, client, systemCtx(client, ts.B.Company)), "system in B", rowsB)
}

func TestChatHistoryMemberSeesOnlyOwnRows(t *testing.T) {
	client := newPGClient(t)
	a := seedTenants(t, client).A

	other := client.User.Create().SetEmail("a-member2@example.invalid").SetFirstName("a-member2").
		SetPassword("x").SetStatus(user.StatusActivated).SaveX(a.Ctx)
	client.UserProject.Create().SetUserID(other.ID).SetProjectID(a.Project.ID).
		SetScopes([]string{"write_requests", "read_requests"}).SaveX(a.Ctx)

	mine := writeHistory(t, client, a.Company, a.Project, a.Member)
	theirs := writeHistory(t, client, a.Company, a.Project, other)

	scope := contexts.CompanyScope{CompanyID: a.Company.ID}

	memberCtx := userCtx(t, client, a.Member, a.Company, scope, a.Project.ID)
	requireVisible(t, visibleRows(t, client, memberCtx), "member 1", mine)

	otherCtx := userCtx(t, client, other, a.Company, scope, a.Project.ID)
	requireVisible(t, visibleRows(t, client, otherCtx), "member 2", theirs)

	ownerCtx := userCtx(t, client, a.DeptOwner, a.Company, scope, a.Project.ID)
	requireVisible(t, visibleRows(t, client, ownerCtx), "dept owner", mine, theirs)

	// Without a department in context a member has no read scope at all.
	noProject := userCtx(t, client, a.Member, a.Company, scope, 0)
	_, err := client.ChatConversation.Query().IDs(noProject)
	require.Error(t, err, "member without a department must not read chat history")

	// No user-facing write path: even the department owner cannot write.
	_, err = client.ChatFeedback.Create().SetID(uuid.Must(uuid.NewV7())).SetProjectID(a.Project.ID).
		SetMessageID(mine.Message).SetUserID(a.DeptOwner.ID).SetSource("user").Save(ownerCtx)
	require.Error(t, err, "dept owner must not write chat feedback")
}

func TestChatHistoryForeignPlatformAdminReadOnly(t *testing.T) {
	client := newPGClient(t)
	ts := seedTenants(t, client)

	seed := authz.WithTestBypass(ent.NewContext(context.Background(), client))
	platform := client.Company.Create().SetName("Platform").SetIsPlatform(true).SaveX(seed)
	admin := client.User.Create().SetEmail("root@example.invalid").SetFirstName("root").SetPassword("x").
		SetStatus(user.StatusActivated).SetIsOwner(true).SetIsPlatformAdmin(true).
		SaveX(contexts.WithCompany(seed, contexts.CompanyScope{CompanyID: platform.ID}))

	rowsA := writeHistory(t, client, ts.A.Company, ts.A.Project, ts.A.Member)
	rowsB := writeHistory(t, client, ts.B.Company, ts.B.Project, ts.B.Member)

	ctx := userCtx(t, client, admin, platform, contexts.CompanyScope{CompanyID: ts.B.Company.ID, Foreign: true}, 0)

	got := visibleRows(t, client, ctx)
	requireVisible(t, got, "platform admin in B", rowsB)
	for table, id := range rowsA.byTable() {
		require.NotContains(t, got[table], id, "platform admin in B sees company A %s", table)
	}

	_, err := client.ChatFeedback.Create().SetID(uuid.Must(uuid.NewV7())).SetProjectID(ts.B.Project.ID).
		SetMessageID(rowsB.Message).SetUserID(admin.ID).SetSource("user").Save(ctx)
	require.Error(t, err, "platform admin in a foreign company must not submit feedback")
	require.Equal(t, 1, client.ChatFeedback.Query().CountX(systemCtx(client, ts.B.Company)))
}

func TestChatHistoryCrossCompanyWriteRejected(t *testing.T) {
	client := newPGClient(t)
	ts := seedTenants(t, client)

	_, err := client.ChatConversation.Create().SetID(uuid.Must(uuid.NewV7())).
		SetProjectID(ts.B.Project.ID).SetUserID(ts.B.Member.ID).
		Save(systemCtx(client, ts.A.Company))
	require.Error(t, err)
	require.True(t, errors.Is(err, schematype.ErrCrossCompanyWrite), "got %v", err)
}

// addMemberWithKey adds another department member with an API key of their own.
func addMemberWithKey(t *testing.T, client *ent.Client, tn tenant, name string, scopes []string) (*ent.User, tenant) {
	t.Helper()

	u := client.User.Create().SetEmail(name + "@example.invalid").SetFirstName(name).
		SetPassword("x").SetStatus(user.StatusActivated).SaveX(tn.Ctx)
	client.UserProject.Create().SetUserID(u.ID).SetProjectID(tn.Project.ID).
		SetScopes([]string{"write_requests", "read_requests"}).SaveX(tn.Ctx)

	key := client.APIKey.Create().SetName(name + "-key").SetKey("ah-" + name + "-chat-key").
		SetUserID(u.ID).SetProjectID(tn.Project.ID).SetType(apikey.TypeUser).SetScopes(scopes).SaveX(tn.Ctx)

	withKey := tn
	withKey.APIKey = key

	return u, withKey
}

func TestChatHistoryAPIKeyReadsOnlyCreatorRows(t *testing.T) {
	client := newPGClient(t)
	a := seedTenants(t, client).A

	other, otherTn := addMemberWithKey(t, client, a, "a-member2", []string{"write_requests"})

	mine := writeHistory(t, client, a.Company, a.Project, a.Member)
	theirs := writeHistory(t, client, a.Company, a.Project, other)

	requireVisible(t, visibleRows(t, client, apiKeyCtx(t, client, a)), "key of member 1", mine)
	requireVisible(t, visibleRows(t, client, apiKeyCtx(t, client, otherTn)), "key of member 2", theirs)
}

func TestChatHistoryAPIKeyCannotReadNullUserFeedback(t *testing.T) {
	client := newPGClient(t)
	a := seedTenants(t, client).A

	mine := writeHistory(t, client, a.Company, a.Project, a.Member)
	orphan := client.ChatFeedback.Create().SetID(uuid.Must(uuid.NewV7())).SetProjectID(a.Project.ID).
		SetMessageID(mine.Message).SetLlmRequestID(mine.LLMRequest).SetSource("model_eval").
		SaveX(systemCtx(client, a.Company))

	ids, err := client.ChatFeedback.Query().IDs(apiKeyCtx(t, client, a))
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{mine.Feedback}, ids)
	require.NotContains(t, ids, orphan.ID)
}

func TestChatHistoryAPIKeyWithoutScopeDenied(t *testing.T) {
	client := newPGClient(t)
	a := seedTenants(t, client).A

	_, noScope := addMemberWithKey(t, client, a, "a-noscope", []string{"read_requests"})
	writeHistory(t, client, a.Company, a.Project, a.Member)

	_, err := client.ChatConversation.Query().IDs(apiKeyCtx(t, client, noScope))
	require.Error(t, err)
	require.True(t, errors.Is(err, privacy.Deny), "got %v", err)
}

// visibleOrDenied is visibleRows, except a query denied outright counts as nothing visible.
func visibleOrDenied(t *testing.T, client *ent.Client, ctx context.Context) map[string][]uuid.UUID {
	t.Helper()

	out := map[string][]uuid.UUID{}

	queries := map[string]func() ([]uuid.UUID, error){
		"conversation":   func() ([]uuid.UUID, error) { return client.ChatConversation.Query().IDs(ctx) },
		"message":        func() ([]uuid.UUID, error) { return client.ChatMessage.Query().IDs(ctx) },
		"attachment":     func() ([]uuid.UUID, error) { return client.ChatAttachment.Query().IDs(ctx) },
		"llm_request":    func() ([]uuid.UUID, error) { return client.ChatLLMRequest.Query().IDs(ctx) },
		"llm_attempt":    func() ([]uuid.UUID, error) { return client.ChatLLMAttempt.Query().IDs(ctx) },
		"classification": func() ([]uuid.UUID, error) { return client.ChatClassification.Query().IDs(ctx) },
		"feedback":       func() ([]uuid.UUID, error) { return client.ChatFeedback.Query().IDs(ctx) },
	}

	for table, q := range queries {
		ids, err := q()
		if err != nil {
			require.True(t, errors.Is(err, privacy.Deny), "%s: unexpected error %v", table, err)
			continue
		}

		out[table] = ids
	}

	return out
}

// Anti-goal 2: a department's members, owner and keys never see another department's history in the same
// company, even when the request names that department; only the company admin sees both.
func TestChatHistoryDepartmentIsolation(t *testing.T) {
	client := newPGClient(t)
	a := seedTenants(t, client).A

	dept2 := client.Project.Create().SetName("a-dept2").SetStatus(project.StatusActive).SaveX(a.Ctx)
	member2 := client.User.Create().SetEmail("a-dept2-member@example.invalid").SetFirstName("a-dept2-member").
		SetPassword("x").SetStatus(user.StatusActivated).SaveX(a.Ctx)
	client.UserProject.Create().SetUserID(member2.ID).SetProjectID(dept2.ID).
		SetScopes([]string{"write_requests", "read_requests"}).SaveX(a.Ctx)

	rows1 := writeHistory(t, client, a.Company, a.Project, a.Member)
	rows2 := writeHistory(t, client, a.Company, dept2, member2)

	scope := contexts.CompanyScope{CompanyID: a.Company.ID}

	outsiders := map[string]context.Context{
		"member in own dept":           userCtx(t, client, a.Member, a.Company, scope, a.Project.ID),
		"member naming dept 2":         userCtx(t, client, a.Member, a.Company, scope, dept2.ID),
		"dept owner in own dept":       userCtx(t, client, a.DeptOwner, a.Company, scope, a.Project.ID),
		"dept owner naming dept 2":     userCtx(t, client, a.DeptOwner, a.Company, scope, dept2.ID),
		"dept owner without a project": userCtx(t, client, a.DeptOwner, a.Company, scope, 0),
		"api key of dept 1":            apiKeyCtx(t, client, a),
	}

	for who, ctx := range outsiders {
		t.Run(who, func(t *testing.T) {
			got := visibleOrDenied(t, client, ctx)
			for table, id := range rows2.byTable() {
				require.NotContains(t, got[table], id, "%s sees department 2 %s", who, table)
			}
		})
	}

	// Positive controls: the first department's rows are readable in its own context, and dept 2's member
	// reads its own, so the empty results above are isolation rather than missing data.
	requireVisible(t, visibleRows(t, client, userCtx(t, client, a.DeptOwner, a.Company, scope, a.Project.ID)),
		"dept owner in own dept", rows1)
	requireVisible(t, visibleRows(t, client, userCtx(t, client, member2, a.Company, scope, dept2.ID)),
		"dept 2 member", rows2)

	adminCtx := userCtx(t, client, a.Admin, a.Company, scope, 0)
	requireVisible(t, visibleRows(t, client, adminCtx), "company admin", rows1, rows2)
}
