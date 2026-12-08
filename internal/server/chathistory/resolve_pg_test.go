// 职责: 在 PostgreSQL 上验证会话识别和增量消息（spec 第 7 节第 1–6 步和第 2a 步逐条锚定）。
// 关联文件:
//   internal/server/chathistory/resolve.go
//   internal/server/chathistory/resolve_anchor.go
//   internal/server/chathistory/pg_helper_test.go
// 注意事项:
//   applyForTest 只是 Task 10 写入器之前的最小替身：建会话、按 max(sequence)+1 写消息、刷新 last_message_at，
//   不做唯一冲突改写，只用来铺垫前几轮。

package chathistory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/apikey"
	"github.com/looplj/axonhub/internal/ent/chatmessage"
	"github.com/looplj/axonhub/internal/pkg/xtime"
	"github.com/looplj/axonhub/llm"
)

// resolveEnv holds one open transaction in company A's worker context.
type resolveEnv struct {
	t      *testing.T
	client *ent.Client
	ts     tenants
	ctx    context.Context
	tx     *ent.Tx
}

func newResolveEnv(t *testing.T) *resolveEnv {
	t.Helper()

	client := newPGClient(t)
	ts := seedTenants(t, client)
	ctx := systemCtx(client, ts.A.Company)

	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })

	return &resolveEnv{t: t, client: client, ts: ts, ctx: ctx, tx: tx}
}

// event builds an event of tenant tn's member using tn's API key; out == "" means no answer.
func (e *resolveEnv) event(tn tenant, msgs []llm.Message, out string) *Event {
	ev := &Event{
		Version:         EventVersion,
		LLMRequestID:    uuid.Must(uuid.NewV7()),
		OutputMessageID: uuid.Must(uuid.NewV7()),
		CompanyID:       tn.Company.ID,
		ProjectID:       tn.Project.ID,
		UserID:          tn.Member.ID,
		APIKeyID:        &tn.APIKey.ID,
		Messages:        msgs,
		Platform:        "api",
		Application:     "test-app",
		UserAgent:       "test-agent/1.0",
	}
	if out != "" {
		a := textMsg("assistant", out)
		ev.Output = &a
		ev.OutputStatus = OutputCompleted
	}

	return ev
}

func (e *resolveEnv) resolve(ev *Event) *Resolution {
	e.t.Helper()

	res, err := Resolve(e.ctx, e.tx, ev)
	require.NoError(e.t, err)
	requireUniqueContext(e.t, res)

	return res
}

// requireUniqueContext asserts that no stored message is listed twice as context.
func requireUniqueContext(t *testing.T, res *Resolution) {
	t.Helper()

	seen := map[uuid.UUID]bool{}
	for _, id := range res.ContextMessageIDs {
		require.False(t, seen[id], "context message %s listed twice", id)
		seen[id] = true
	}
}

// turn resolves ev and writes the result, like one processed event.
func (e *resolveEnv) turn(ev *Event) *Resolution {
	e.t.Helper()

	res := e.resolve(ev)
	applyForTest(e.t, e.ctx, e.tx, ev, res)

	return res
}

func (e *resolveEnv) msg(id uuid.UUID) *ent.ChatMessage {
	e.t.Helper()
	return e.tx.ChatMessage.GetX(e.ctx, id)
}

// applyForTest is a minimal writer: creates the conversation if new and inserts NewMessages with sequence = max+1.
func applyForTest(t *testing.T, ctx context.Context, tx *ent.Tx, ev *Event, res *Resolution) {
	t.Helper()

	if res.NewConversation != nil {
		res.NewConversation.SaveX(ctx)
	}

	var seq int32

	last, err := tx.ChatMessage.Query().Where(chatmessage.ConversationID(res.ConversationID)).
		Order(ent.Desc(chatmessage.FieldSequence)).First(ctx)
	if err == nil {
		seq = last.Sequence
	} else {
		require.True(t, ent.IsNotFound(err), "%v", err)
	}

	for _, m := range res.NewMessages {
		seq++
		content, err := json.Marshal(m.Msg)
		require.NoError(t, err)
		tx.ChatMessage.Create().SetID(m.ID).SetConversationID(m.ConversationID).SetProjectID(ev.ProjectID).
			SetSequence(seq).SetNillableParentMessageID(m.ParentID).SetRole(m.Msg.Role).
			SetContent(content).SetContentHash(m.ContentHash).SetPrefixHash(m.PrefixHash).SetStatus(m.Status).
			SaveX(ctx)
	}

	tx.ChatConversation.UpdateOneID(res.ConversationID).SetLastMessageAt(xtime.UTCNow()).ExecX(ctx)
}

func sysMsg(s string) llm.Message  { return textMsg("system", s) }
func userMsg(s string) llm.Message { return textMsg("user", s) }
func asstMsg(s string) llm.Message { return textMsg("assistant", s) }

func toolCallMsg(callID, name, args string) llm.Message {
	return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{
		ID: callID, Type: "function", Function: llm.FunctionCall{Name: name, Arguments: args},
	}}}
}

func toolResultMsg(callID, text string) llm.Message {
	m := textMsg("tool", text)
	m.ToolCallID = ptr(callID)

	return m
}

func msgText(m llm.Message) string {
	if m.Content.Content != nil {
		return *m.Content.Content
	}

	if len(m.ToolCalls) > 0 {
		return "call:" + m.ToolCalls[0].Function.Name
	}

	return ""
}

// texts lists "role:text" of the new messages in write order.
func texts(res *Resolution) []string {
	out := make([]string, 0, len(res.NewMessages))
	for _, m := range res.NewMessages {
		out = append(out, m.Msg.Role+":"+msgText(m.Msg))
	}

	return out
}

func TestResolveNewConversation(t *testing.T) {
	e := newResolveEnv(t)
	req := []llm.Message{sysMsg("sys"), userMsg("u1")}
	ev := e.event(e.ts.A, req, "a1")

	res := e.turn(ev)
	require.NotNil(t, res.NewConversation)
	require.Equal(t, []string{"system:sys", "user:u1", "assistant:a1"}, texts(res))
	require.False(t, res.HistoryRewritten || res.ParentInferred || res.Anchored || res.HistoryIncomplete)

	sys, u1, a1 := res.NewMessages[0], res.NewMessages[1], res.NewMessages[2]
	require.Nil(t, sys.ParentID)
	require.Equal(t, sys.ID, *u1.ParentID)
	require.Equal(t, u1.ID, *a1.ParentID)
	require.Equal(t, ev.OutputMessageID, a1.ID)
	require.False(t, a1.ClientHistory)
	require.Equal(t, OutputCompleted, a1.Status)

	ph := PrefixHashes(append(req, *ev.Output))
	for i, m := range res.NewMessages {
		require.Equal(t, ph[i], m.PrefixHash, "message %d", i)
		require.Equal(t, res.ConversationID, m.ConversationID)
	}

	require.Equal(t, []uuid.UUID{sys.ID, u1.ID}, res.ContextMessageIDs)
	require.Equal(t, u1.ID, res.InputMessageID)

	conv := e.tx.ChatConversation.GetX(e.ctx, res.ConversationID)
	require.Equal(t, e.ts.A.Project.ID, conv.ProjectID)
	require.Equal(t, e.ts.A.Member.ID, conv.UserID)
	require.Equal(t, e.ts.A.APIKey.ID, *conv.APIKeyID)
	require.Nil(t, conv.EndUserID)
	require.Nil(t, conv.ExternalID)
	require.Equal(t, "active", conv.Status)
	require.Equal(t, "manual", *conv.RoutingMode)
	require.Equal(t, "api", *conv.Platform)
	require.Equal(t, "test-app", *conv.Application)
	require.Equal(t, "test-agent/1.0", *conv.UserAgent)
	require.EqualValues(t, 1, conv.SchemaVersion)
	require.Equal(t, uuid.Version(7), conv.ID.Version())
}

func TestResolveSecondTurnWritesOnlyDelta(t *testing.T) {
	e := newResolveEnv(t)

	ev1 := e.event(e.ts.A, []llm.Message{sysMsg("sys"), userMsg("u1")}, "a1")
	ev1.Output.ReasoningContent = ptr("thinking")
	r1 := e.turn(ev1)

	req2 := []llm.Message{sysMsg("sys"), userMsg("u1"), asstMsg("a1"), userMsg("u2")}
	r2 := e.turn(e.event(e.ts.A, req2, "a2"))
	require.Nil(t, r2.NewConversation)
	require.Equal(t, r1.ConversationID, r2.ConversationID)
	require.Equal(t, []string{"user:u2", "assistant:a2"}, texts(r2))
	require.False(t, r2.ParentInferred || r2.Anchored || r2.HistoryRewritten)
	require.Zero(t, r2.UnmatchedContextCount)

	sys, u1, a1 := r1.NewMessages[0].ID, r1.NewMessages[1].ID, r1.NewMessages[2].ID
	u2 := r2.NewMessages[0]
	require.Equal(t, a1, *u2.ParentID)
	require.Equal(t, PrefixHashes(req2)[3], u2.PrefixHash)
	require.Equal(t, u2.ID, *r2.NewMessages[1].ParentID)
	require.Equal(t, u2.PrefixHash, r2.NewMessages[1].PrefixHash)
	require.Equal(t, []uuid.UUID{sys, u1, a1, u2.ID}, r2.ContextMessageIDs)
	require.Equal(t, u2.ID, r2.InputMessageID)
}

func TestResolveMatchesEchoedToolCallAnswer(t *testing.T) {
	e := newResolveEnv(t)

	ev1 := e.event(e.ts.A, []llm.Message{sysMsg("sys"), userMsg("u1")}, "")
	call := toolCallMsg("call_orig", "lookup", `{"q":"x","n":1}`)
	ev1.Output = &call
	r1 := e.turn(ev1)

	req2 := []llm.Message{
		sysMsg("sys"), userMsg("u1"),
		toolCallMsg("toolu_rewritten", "lookup", `{"n":1,"q":"x"}`),
		toolResultMsg("toolu_rewritten", "result"),
	}
	r2 := e.turn(e.event(e.ts.A, req2, "done"))
	require.Equal(t, r1.ConversationID, r2.ConversationID)
	require.Equal(t, []string{"tool:result", "assistant:done"}, texts(r2))
	require.Equal(t, ev1.OutputMessageID, *r2.NewMessages[0].ParentID)
	require.False(t, r2.ParentInferred)
	require.Equal(t, ev1.OutputMessageID, r2.ContextMessageIDs[2])
}

func TestResolveRegenerate(t *testing.T) {
	e := newResolveEnv(t)
	req := []llm.Message{sysMsg("sys"), userMsg("u1")}

	r1 := e.turn(e.event(e.ts.A, req, "a1"))
	ev2 := e.event(e.ts.A, req, "a1b")
	r2 := e.turn(ev2)

	u1 := r1.NewMessages[1].ID
	require.Nil(t, r2.NewConversation)
	require.Equal(t, r1.ConversationID, r2.ConversationID)
	require.Equal(t, []string{"assistant:a1b"}, texts(r2))
	require.Equal(t, ev2.OutputMessageID, r2.NewMessages[0].ID)
	require.Equal(t, u1, *r2.NewMessages[0].ParentID)
	require.Equal(t, u1, r2.InputMessageID)
	require.Equal(t, []uuid.UUID{r1.NewMessages[0].ID, u1}, r2.ContextMessageIDs)
}

func TestResolveBranchParentInferred(t *testing.T) {
	e := newResolveEnv(t)
	req := []llm.Message{sysMsg("sys"), userMsg("u1")}

	ev1 := e.event(e.ts.A, req, "a1")
	e.turn(ev1)
	ev2 := e.event(e.ts.A, req, "a1b")
	e.turn(ev2)

	// Echoing the older answer picks it by content_hash, not the latest one.
	older := e.turn(e.event(e.ts.A, []llm.Message{sysMsg("sys"), userMsg("u1"), asstMsg("a1"), userMsg("u2 on a1")}, "x"))
	require.False(t, older.ParentInferred)
	require.Equal(t, ev1.OutputMessageID, *older.NewMessages[0].ParentID)

	req3 := []llm.Message{sysMsg("sys"), userMsg("u1"), asstMsg("edited by client"), userMsg("u2")}
	r3 := e.turn(e.event(e.ts.A, req3, "a2"))
	require.Equal(t, []string{"user:u2", "assistant:a2"}, texts(r3))
	require.True(t, r3.ParentInferred)
	require.Equal(t, ev2.OutputMessageID, *r3.NewMessages[0].ParentID)
	require.Equal(t, ev2.OutputMessageID, r3.ContextMessageIDs[2])
}

func TestResolveClientHistoryAnswer(t *testing.T) {
	e := newResolveEnv(t)

	r1 := e.turn(e.event(e.ts.A, []llm.Message{sysMsg("sys"), userMsg("u1")}, ""))
	require.Equal(t, []string{"system:sys", "user:u1"}, texts(r1))
	require.Equal(t, r1.NewMessages[1].ID, r1.InputMessageID)

	req2 := []llm.Message{sysMsg("sys"), userMsg("u1"), asstMsg("a1 from client"), userMsg("u2")}
	r2 := e.turn(e.event(e.ts.A, req2, "a2"))
	require.Equal(t, r1.ConversationID, r2.ConversationID)
	require.Equal(t, []string{"assistant:a1 from client", "user:u2", "assistant:a2"}, texts(r2))

	a1 := r2.NewMessages[0]
	require.True(t, a1.ClientHistory)
	require.Equal(t, r1.NewMessages[1].ID, *a1.ParentID)
	require.Equal(t, PrefixHashes(req2)[2], a1.PrefixHash)
	require.Equal(t, a1.ID, *r2.NewMessages[1].ParentID)
	require.False(t, r2.NewMessages[2].ClientHistory)
	require.False(t, r2.ParentInferred)
}

func TestResolveExternalIDHistoryRewritten(t *testing.T) {
	e := newResolveEnv(t)

	ev1 := e.event(e.ts.A, []llm.Message{sysMsg("sys"), userMsg("u1")}, "a1")
	ev1.ExternalID = "thread-1"
	r1 := e.turn(ev1)
	require.NotNil(t, r1.NewConversation)
	require.False(t, r1.HistoryRewritten)

	conv := e.tx.ChatConversation.GetX(e.ctx, r1.ConversationID)
	require.Equal(t, "thread-1", *conv.ExternalID)

	req2 := []llm.Message{sysMsg("other sys"), userMsg("other")}
	ev2 := e.event(e.ts.A, req2, "b")
	ev2.ExternalID = "thread-1"
	r2 := e.turn(ev2)
	require.Nil(t, r2.NewConversation)
	require.Equal(t, r1.ConversationID, r2.ConversationID)
	require.True(t, r2.HistoryRewritten)
	require.False(t, r2.Anchored)
	require.Equal(t, []string{"system:other sys", "user:other", "assistant:b"}, texts(r2))
	require.Nil(t, r2.NewMessages[0].ParentID)
	require.Equal(t, PrefixHashes(req2)[1], r2.NewMessages[1].PrefixHash)
}

func TestResolveCallerScopeIsolation(t *testing.T) {
	e := newResolveEnv(t)
	a := e.ts.A
	req := []llm.Message{sysMsg("you are helpful"), userMsg("hello")}

	seed := authz.WithTestBypass(e.ctx)
	key2 := e.tx.APIKey.Create().SetName("a-key-2").SetKey("ah-a-chat-key-2").SetUserID(a.Member.ID).
		SetProjectID(a.Project.ID).SetType(apikey.TypeUser).SaveX(seed)

	base := e.turn(e.event(a, req, "hi"))
	require.NotNil(t, base.NewConversation)

	convs := map[uuid.UUID]string{base.ConversationID: "base"}
	check := func(name string, ev *Event) *Resolution {
		t.Helper()

		r := e.turn(ev)
		require.NotNil(t, r.NewConversation, name)
		require.False(t, r.Anchored, name)
		require.Len(t, r.NewMessages, 3, name)
		_, dup := convs[r.ConversationID]
		require.False(t, dup, name)
		convs[r.ConversationID] = name

		return r
	}

	other := e.event(a, req, "hi")
	other.UserID = a.DeptOwner.ID
	other.APIKeyID = nil
	check("other user", other)

	check("other key", func() *Event { ev := e.event(a, req, "hi"); ev.APIKeyID = &key2.ID; return ev }())
	check("end user 1", func() *Event { ev := e.event(a, req, "hi"); ev.EndUserID = "eu-1"; return ev }())
	check("end user 2", func() *Event { ev := e.event(a, req, "hi"); ev.EndUserID = "eu-2"; return ev }())

	playground := e.event(a, req, "hi")
	playground.APIKeyID = nil
	pg := check("playground", playground)

	// NULL api_key_id and end_user_id still match their own conversation.
	next := e.event(a, []llm.Message{sysMsg("you are helpful"), userMsg("hello"), asstMsg("hi"), userMsg("more")}, "ok")
	next.APIKeyID = nil
	r := e.turn(next)
	require.Equal(t, pg.ConversationID, r.ConversationID)
	require.Equal(t, []string{"user:more", "assistant:ok"}, texts(r))
}

func TestResolveSameUserSameExternalIDDifferentKeys(t *testing.T) {
	e := newResolveEnv(t)
	a := e.ts.A
	seed := authz.WithTestBypass(e.ctx)
	key2 := e.tx.APIKey.Create().SetName("a-key-2").SetKey("ah-a-chat-key-2").SetUserID(a.Member.ID).
		SetProjectID(a.Project.ID).SetType(apikey.TypeUser).SaveX(seed)

	ev1 := e.event(a, []llm.Message{userMsg("u1")}, "a1")
	ev1.ExternalID = "thread-x"
	r1 := e.turn(ev1)

	ev2 := e.event(a, []llm.Message{userMsg("u1"), asstMsg("a1"), userMsg("u2")}, "a2")
	ev2.ExternalID = "thread-x"
	ev2.APIKeyID = &key2.ID
	r2 := e.turn(ev2)
	require.Nil(t, r2.NewConversation)
	require.Equal(t, r1.ConversationID, r2.ConversationID)
	require.Equal(t, []string{"user:u2", "assistant:a2"}, texts(r2))
}

func TestResolveSameBatchDuplicateFirstTurn(t *testing.T) {
	e := newResolveEnv(t)
	req := []llm.Message{sysMsg("sys"), userMsg("u1")}

	r1 := e.turn(e.event(e.ts.A, req, "a1"))
	r2 := e.turn(e.event(e.ts.A, req, "a1"))
	require.Nil(t, r2.NewConversation)
	require.Equal(t, r1.ConversationID, r2.ConversationID)
	require.Equal(t, []string{"assistant:a1"}, texts(r2))

	u1 := r1.NewMessages[1].ID
	require.Equal(t, u1, *r2.NewMessages[0].ParentID)
	require.Equal(t, 1, e.tx.ChatMessage.Query().Where(chatmessage.ConversationID(r1.ConversationID),
		chatmessage.Role("user")).CountX(e.ctx))
	require.Equal(t, 2, e.tx.ChatMessage.Query().Where(chatmessage.ParentMessageID(u1)).CountX(e.ctx))
}

func TestResolveOutOfOrder(t *testing.T) {
	e := newResolveEnv(t)

	r1 := e.turn(e.event(e.ts.A, []llm.Message{sysMsg("sys"), userMsg("u1")}, "a1"))

	req3 := []llm.Message{sysMsg("sys"), userMsg("u1"), asstMsg("a1"), userMsg("u2"), asstMsg("a2"), userMsg("u3")}
	r3 := e.turn(e.event(e.ts.A, req3, "a3"))
	require.Equal(t, r1.ConversationID, r3.ConversationID)
	require.Equal(t, []string{"user:u2", "assistant:a2", "user:u3", "assistant:a3"}, texts(r3))
	require.True(t, r3.NewMessages[1].ClientHistory)

	req2 := []llm.Message{sysMsg("sys"), userMsg("u1"), asstMsg("a1"), userMsg("u2")}
	ev2 := e.event(e.ts.A, req2, "a2")
	r2 := e.turn(ev2)
	require.Equal(t, r1.ConversationID, r2.ConversationID)
	require.Equal(t, []string{"assistant:a2"}, texts(r2))
	require.Equal(t, r3.NewMessages[0].ID, *r2.NewMessages[0].ParentID)
	require.Equal(t, r3.NewMessages[0].ID, r2.InputMessageID)
}

func TestResolveCrossCompanyInvisible(t *testing.T) {
	e := newResolveEnv(t)
	b := e.ts.B
	ctxB := systemCtx(e.client, b.Company)
	req := []llm.Message{sysMsg("sys"), userMsg("u1")}

	evB := e.event(b, req, "a1")
	evB.ExternalID = "thread-b"
	resB, err := Resolve(ctxB, e.tx, evB)
	require.NoError(t, err)
	applyForTest(t, ctxB, e.tx, evB, resB)

	evB2 := e.event(b, req, "a1")
	resB2, err := Resolve(ctxB, e.tx, evB2)
	require.NoError(t, err)
	require.Equal(t, resB.ConversationID, resB2.ConversationID, "visible inside company B")

	// Company A's worker context sees none of B's rows, with or without the thread ID.
	r := e.resolve(e.event(b, req, "a1"))
	require.NotNil(t, r.NewConversation)
	require.NotEqual(t, resB.ConversationID, r.ConversationID)
	require.Len(t, r.NewMessages, 3)

	withThread := e.event(b, req, "a1")
	withThread.ExternalID = "thread-b"
	r = e.resolve(withThread)
	require.NotNil(t, r.NewConversation)
	require.Len(t, r.NewMessages, 3)
}

func TestResolveAnchorsWhenSystemPromptChangesEveryTurn(t *testing.T) {
	e := newResolveEnv(t)
	sysAt := func(n int) llm.Message { return sysMsg(fmt.Sprintf("sys, now is 2026-12-02 10:0%d", n)) }

	r1 := e.turn(e.event(e.ts.A, []llm.Message{sysAt(1), userMsg("u1")}, "a1"))
	u1, a1 := r1.NewMessages[1], r1.NewMessages[2]

	req2 := []llm.Message{sysAt(2), userMsg("u1"), asstMsg("a1"), userMsg("u2")}
	r2 := e.turn(e.event(e.ts.A, req2, "a2"))
	require.Equal(t, r1.ConversationID, r2.ConversationID)
	require.Nil(t, r2.NewConversation)
	require.True(t, r2.Anchored)
	require.Equal(t, 1, r2.UnmatchedContextCount)
	require.Equal(t, []string{"user:u2", "assistant:a2"}, texts(r2))
	u2 := r2.NewMessages[0]
	require.Equal(t, a1.ID, *u2.ParentID)
	require.Equal(t, NextPrefixHash(u1.PrefixHash, ContentHash(userMsg("u2"))), u2.PrefixHash)
	require.Equal(t, []uuid.UUID{u1.ID, a1.ID, u2.ID}, r2.ContextMessageIDs)

	req3 := []llm.Message{sysAt(3), userMsg("u1"), asstMsg("a1"), userMsg("u2"), asstMsg("a2"), userMsg("u3")}
	r3 := e.turn(e.event(e.ts.A, req3, "a3"))
	require.Equal(t, r1.ConversationID, r3.ConversationID)
	require.True(t, r3.Anchored)
	require.Equal(t, 1, r3.UnmatchedContextCount)
	require.Equal(t, []string{"user:u3", "assistant:a3"}, texts(r3))
	u3 := r3.NewMessages[0]
	require.Equal(t, r2.NewMessages[1].ID, *u3.ParentID)
	require.Equal(t, NextPrefixHash(u2.PrefixHash, ContentHash(userMsg("u3"))), u3.PrefixHash)
	require.Equal(t, []uuid.UUID{u1.ID, a1.ID, u2.ID, r2.NewMessages[1].ID, u3.ID}, r3.ContextMessageIDs)
}

func TestResolveClaudeCodeBillingHeaderMatchesStrictly(t *testing.T) {
	e := newResolveEnv(t)
	head := func(cch string) []llm.Message {
		return []llm.Message{sysMsg(billingHeader(cch)), sysMsg("You are a Claude agent."), userMsg("u1")}
	}

	r1 := e.turn(e.event(e.ts.A, head("2b0e6"), "a1"))

	req2 := append(head("01e0c"), asstMsg("a1"), userMsg("u2"))
	r2 := e.turn(e.event(e.ts.A, req2, "a2"))
	require.Equal(t, r1.ConversationID, r2.ConversationID)
	require.False(t, r2.Anchored || r2.HistoryRewritten || r2.ParentInferred)
	require.Zero(t, r2.UnmatchedContextCount)
	require.Equal(t, []string{"user:u2", "assistant:a2"}, texts(r2))
	require.Equal(t, PrefixHashes(req2)[4], r2.NewMessages[0].PrefixHash)
}

func TestResolveAnchorsWhenOldToolResultCleared(t *testing.T) {
	e := newResolveEnv(t)
	withThread := func(msgs []llm.Message, out string) *Event {
		ev := e.event(e.ts.A, msgs, out)
		ev.ExternalID = "thread-tools"

		return ev
	}

	ev1 := withThread([]llm.Message{sysMsg("sys"), userMsg("u1")}, "")
	call := toolCallMsg("call_1", "read_file", `{"path":"a.go"}`)
	ev1.Output = &call
	r1 := e.turn(ev1)

	h2 := []llm.Message{sysMsg("sys"), userMsg("u1"), call, toolResultMsg("call_1", "big file content")}
	r2 := e.turn(withThread(h2, "a1b"))
	require.Equal(t, []string{"tool:big file content", "assistant:a1b"}, texts(r2))

	h3 := append(append([]llm.Message{}, h2...), asstMsg("a1b"), userMsg("u2"))
	r3 := e.turn(withThread(h3, "a2"))
	require.Equal(t, []string{"user:u2", "assistant:a2"}, texts(r3))

	h4 := []llm.Message{
		sysMsg("sys"), userMsg("u1"), call, toolResultMsg("call_1", "[cleared]"),
		asstMsg("a1b"), userMsg("u2"), asstMsg("a2"), userMsg("u3"),
	}
	r4 := e.turn(withThread(h4, "a3"))
	require.Equal(t, r1.ConversationID, r4.ConversationID)
	require.True(t, r4.Anchored)
	require.False(t, r4.HistoryRewritten)
	require.Equal(t, 1, r4.UnmatchedContextCount)
	require.Equal(t, []string{"user:u3", "assistant:a3"}, texts(r4))
	require.Equal(t, r3.NewMessages[1].ID, *r4.NewMessages[0].ParentID)
	require.Equal(t, []uuid.UUID{
		r1.NewMessages[0].ID, r1.NewMessages[1].ID, ev1.OutputMessageID,
		r2.NewMessages[1].ID, r3.NewMessages[0].ID, r3.NewMessages[1].ID, r4.NewMessages[0].ID,
	}, r4.ContextMessageIDs)
}

func TestResolveAnchorPicksMostOverlappingConversation(t *testing.T) {
	e := newResolveEnv(t)
	thread := func(id string, msgs []llm.Message, out string) *Resolution {
		ev := e.event(e.ts.A, msgs, out)
		ev.ExternalID = id

		return e.turn(ev)
	}

	x := thread("x", []llm.Message{sysMsg("sys"), userMsg("u1")}, "a1")
	thread("x", []llm.Message{sysMsg("sys"), userMsg("u1"), asstMsg("a1"), userMsg("u2")}, "a2")
	x3 := thread("x", []llm.Message{sysMsg("sys"), userMsg("u1"), asstMsg("a1"), userMsg("u2"), asstMsg("a2"), userMsg("u3")}, "a3")

	// y is more recently active but shares only u1 with the request below.
	y := thread("y", []llm.Message{sysMsg("sys"), userMsg("u1")}, "b1")
	thread("y", []llm.Message{sysMsg("sys"), userMsg("u1"), asstMsg("b1"), userMsg("v2")}, "b2")
	require.NotEqual(t, x.ConversationID, y.ConversationID)

	req := []llm.Message{
		sysMsg("sys rewritten"), userMsg("u1"), asstMsg("a1"), userMsg("u2"), asstMsg("a2"),
		userMsg("u3"), asstMsg("a3"), userMsg("u4"),
	}
	r := e.turn(e.event(e.ts.A, req, "a4"))
	require.Equal(t, x.ConversationID, r.ConversationID)
	require.True(t, r.Anchored)
	require.Equal(t, []string{"user:u4", "assistant:a4"}, texts(r))
	require.Equal(t, x3.NewMessages[len(x3.NewMessages)-1].ID, *r.NewMessages[0].ParentID)
}

func TestResolveAnchorNeverCrossesCaller(t *testing.T) {
	e := newResolveEnv(t)
	a := e.ts.A
	seed := authz.WithTestBypass(e.ctx)
	key2 := e.tx.APIKey.Create().SetName("a-key-2").SetKey("ah-a-chat-key-2").SetUserID(a.Member.ID).
		SetProjectID(a.Project.ID).SetType(apikey.TypeUser).SaveX(seed)

	e.turn(e.event(a, []llm.Message{sysMsg("sys"), userMsg("u1")}, "a1"))
	e.turn(e.event(a, []llm.Message{sysMsg("sys"), userMsg("u1"), asstMsg("a1"), userMsg("u2")}, "a2"))

	req := []llm.Message{sysMsg("sys changed"), userMsg("u1"), asstMsg("a1"), userMsg("u2"), asstMsg("a2"), userMsg("u3")}
	ev := e.event(a, req, "a3")
	ev.APIKeyID = &key2.ID
	r := e.turn(ev)
	require.NotNil(t, r.NewConversation)
	require.False(t, r.Anchored)
	require.Len(t, r.NewMessages, len(req)+1)
	require.Nil(t, r.NewMessages[0].ParentID)
}

func TestResolveHistoryIncompleteAppendsToConversation(t *testing.T) {
	e := newResolveEnv(t)

	ev1 := e.event(e.ts.A, []llm.Message{sysMsg("sys"), userMsg("u1")}, "a1")
	ev1.ExternalID = "resp-thread"
	r1 := e.turn(ev1)

	ev2 := e.event(e.ts.A, []llm.Message{userMsg("u2")}, "a2")
	ev2.ExternalID = "resp-thread"
	ev2.HistoryIncomplete = true
	r2 := e.turn(ev2)
	require.Nil(t, r2.NewConversation)
	require.Equal(t, r1.ConversationID, r2.ConversationID)
	require.True(t, r2.HistoryIncomplete)
	require.False(t, r2.HistoryRewritten)
	require.Equal(t, []string{"user:u2", "assistant:a2"}, texts(r2))

	u2 := r2.NewMessages[0]
	require.Equal(t, ev1.OutputMessageID, *u2.ParentID)
	require.Equal(t, NextPrefixHash(e.msg(ev1.OutputMessageID).PrefixHash, ContentHash(userMsg("u2"))), u2.PrefixHash)
	require.Equal(t, []uuid.UUID{u2.ID}, r2.ContextMessageIDs)
	require.Equal(t, u2.ID, r2.InputMessageID)

	// Without a stored conversation the flag only passes through.
	ev3 := e.event(e.ts.A, []llm.Message{userMsg("u9")}, "a9")
	ev3.ExternalID = "fresh-thread"
	ev3.HistoryIncomplete = true
	r3 := e.resolve(ev3)
	require.NotNil(t, r3.NewConversation)
	require.True(t, r3.HistoryIncomplete)
	require.False(t, r3.HistoryRewritten)
}

func TestResolveAnchorWindowFollowsEventTime(t *testing.T) {
	e := newResolveEnv(t)

	r1 := e.turn(e.event(e.ts.A, []llm.Message{sysMsg("sys v1"), userMsg("u1")}, "a1"))
	e.tx.ChatConversation.UpdateOneID(r1.ConversationID).
		SetLastMessageAt(xtime.UTCNow().Add(-9 * 24 * time.Hour)).ExecX(e.ctx)

	req := []llm.Message{sysMsg("sys v2"), userMsg("u1"), asstMsg("a1"), userMsg("u2")}

	// Replayed from spill: the request happened 3 days ago, when the conversation was 6 days old.
	replayed := e.event(e.ts.A, req, "a2")
	replayed.StartedAt = xtime.UTCNow().Add(-3 * 24 * time.Hour)
	r := e.resolve(replayed)
	require.Nil(t, r.NewConversation)
	require.Equal(t, r1.ConversationID, r.ConversationID)
	require.True(t, r.Anchored)
	require.Equal(t, []string{"user:u2", "assistant:a2"}, texts(r))

	// Without an event time the window ends now and the 9-day-old conversation is out of reach.
	r = e.resolve(e.event(e.ts.A, req, "a2"))
	require.NotNil(t, r.NewConversation)
	require.False(t, r.Anchored)
}

func TestResolveTruncatesOverlongConversationFields(t *testing.T) {
	e := newResolveEnv(t)
	longThread := strings.Repeat("会", 300) // 900 bytes
	longUA := strings.Repeat("ü", 1000)    // 2000 bytes, user_agent is unbounded text
	longApp := strings.Repeat("应", 200)
	longEndUser := strings.Repeat("é", 300)

	mk := func(msgs []llm.Message, out string) *Event {
		ev := e.event(e.ts.A, msgs, out)
		ev.ExternalID = longThread
		ev.EndUserID = longEndUser
		ev.UserAgent = longUA
		ev.Application = longApp
		ev.ApplicationVersion = strings.Repeat("v", 300)
		ev.Platform = strings.Repeat("平", 20)

		return ev
	}

	ev1 := mk([]llm.Message{userMsg("u1")}, "a1")
	r1 := e.turn(ev1)
	require.NotNil(t, r1.NewConversation)
	require.Equal(t, longThread, ev1.ExternalID, "the caller's event is not modified")

	conv := e.tx.ChatConversation.GetX(e.ctx, r1.ConversationID)
	for name, v := range map[string]string{
		"external_id": *conv.ExternalID, "end_user_id": *conv.EndUserID, "application": *conv.Application,
		"application_version": *conv.ApplicationVersion, "platform": *conv.Platform,
	} {
		require.True(t, utf8.ValidString(v), name)
		require.NotEmpty(t, v, name)
	}

	require.Equal(t, strings.Repeat("会", 85), *conv.ExternalID) // 255 bytes
	require.Equal(t, strings.Repeat("é", 127), *conv.EndUserID) // 254 bytes
	require.Equal(t, strings.Repeat("平", 10), *conv.Platform)   // 30 bytes of 32
	require.Equal(t, longUA, *conv.UserAgent)

	// The same over-long thread ID finds the conversation again.
	r2 := e.turn(mk([]llm.Message{userMsg("u1"), asstMsg("a1"), userMsg("u2")}, "a2"))
	require.Nil(t, r2.NewConversation)
	require.Equal(t, r1.ConversationID, r2.ConversationID)
	require.Equal(t, []string{"user:u2", "assistant:a2"}, texts(r2))

	// Without the thread ID the truncated end_user_id still matches the caller's conversation.
	ev3 := mk([]llm.Message{userMsg("u1"), asstMsg("a1"), userMsg("u2"), asstMsg("a2"), userMsg("u3")}, "a3")
	ev3.ExternalID = ""
	r3 := e.turn(ev3)
	require.Equal(t, r1.ConversationID, r3.ConversationID)
	require.Equal(t, []string{"user:u3", "assistant:a3"}, texts(r3))
}

func TestTruncateUTF8(t *testing.T) {
	require.Equal(t, "abc", truncateUTF8("abc", 5))
	require.Equal(t, "ab", truncateUTF8("abc", 2))
	require.Equal(t, "会", truncateUTF8("会会", 5))
	require.Equal(t, "", truncateUTF8("会", 2))
	require.Equal(t, "会会", truncateUTF8("会会", 0), "0 means unbounded")
}

func TestResolveRepeatedUserInputIsNew(t *testing.T) {
	e := newResolveEnv(t)

	r1 := e.turn(e.event(e.ts.A, []llm.Message{sysMsg("s"), userMsg("hi")}, "a1"))
	r2 := e.turn(e.event(e.ts.A, []llm.Message{sysMsg("s"), userMsg("hi"), asstMsg("a1"), userMsg("继续")}, "a2"))

	req3 := []llm.Message{sysMsg("s"), userMsg("hi"), asstMsg("a1"), userMsg("继续"), asstMsg("a2"), userMsg("继续")}
	r3 := e.turn(e.event(e.ts.A, req3, "a3"))
	require.Equal(t, r1.ConversationID, r3.ConversationID)
	require.False(t, r3.Anchored)
	require.Zero(t, r3.UnmatchedContextCount)
	require.Equal(t, []string{"user:继续", "assistant:a3"}, texts(r3))
	require.Equal(t, r2.NewMessages[1].ID, *r3.NewMessages[0].ParentID)
	require.Equal(t, PrefixHashes(req3)[5], r3.NewMessages[0].PrefixHash)
	require.Equal(t, []uuid.UUID{
		r1.NewMessages[0].ID, r1.NewMessages[1].ID, r1.NewMessages[2].ID,
		r2.NewMessages[0].ID, r2.NewMessages[1].ID, r3.NewMessages[0].ID,
	}, r3.ContextMessageIDs)
}

func TestResolveRepeatedToolResultInAgentLoop(t *testing.T) {
	e := newResolveEnv(t)
	call1 := toolCallMsg("c1", "bash", `{"cmd":"a"}`)
	call2 := toolCallMsg("c2", "bash", `{"cmd":"b"}`)

	ev1 := e.event(e.ts.A, []llm.Message{sysMsg("s"), userMsg("do it")}, "")
	ev1.Output = &call1
	e.turn(ev1)

	m2 := []llm.Message{sysMsg("s"), userMsg("do it"), call1, toolResultMsg("c1", "(no output)")}
	ev2 := e.event(e.ts.A, m2, "")
	ev2.Output = &call2
	r2 := e.turn(ev2)
	require.Equal(t, []string{"tool:(no output)", "assistant:call:bash"}, texts(r2))

	m3 := append(append([]llm.Message{}, m2...), call2, toolResultMsg("c2", "(no output)"))
	r3 := e.turn(e.event(e.ts.A, m3, "done"))
	require.Equal(t, r2.ConversationID, r3.ConversationID)
	require.False(t, r3.Anchored)
	require.Equal(t, []string{"tool:(no output)", "assistant:done"}, texts(r3))
	require.Equal(t, ev2.OutputMessageID, *r3.NewMessages[0].ParentID)
	require.NotEqual(t, r2.NewMessages[0].ID, r3.NewMessages[0].ID)
}

func TestResolveAnchorWithRewrittenPromptAndRepeatedInput(t *testing.T) {
	e := newResolveEnv(t)

	r1 := e.turn(e.event(e.ts.A, []llm.Message{sysMsg("s@1"), userMsg("hi")}, "a1"))
	r2 := e.turn(e.event(e.ts.A, []llm.Message{sysMsg("s@2"), userMsg("hi"), asstMsg("a1"), userMsg("继续")}, "a2"))
	require.True(t, r2.Anchored)
	require.Equal(t, []string{"user:继续", "assistant:a2"}, texts(r2))

	req3 := []llm.Message{sysMsg("s@3"), userMsg("hi"), asstMsg("a1"), userMsg("继续"), asstMsg("a2"), userMsg("继续")}
	r3 := e.turn(e.event(e.ts.A, req3, "a3"))
	require.Equal(t, r1.ConversationID, r3.ConversationID)
	require.True(t, r3.Anchored)
	require.Equal(t, 1, r3.UnmatchedContextCount)
	require.Equal(t, []string{"user:继续", "assistant:a3"}, texts(r3))

	newCont := r3.NewMessages[0]
	require.Equal(t, r2.NewMessages[1].ID, *newCont.ParentID)
	require.Equal(t, NextPrefixHash(r2.NewMessages[0].PrefixHash, ContentHash(userMsg("继续"))), newCont.PrefixHash)
	require.Equal(t, []uuid.UUID{
		r1.NewMessages[1].ID, r1.NewMessages[2].ID, r2.NewMessages[0].ID, r2.NewMessages[1].ID, newCont.ID,
	}, r3.ContextMessageIDs)
}

func TestResolveNoNonAnswerMessages(t *testing.T) {
	e := newResolveEnv(t)

	ev1 := e.event(e.ts.A, []llm.Message{sysMsg("s"), userMsg("hi")}, "a1")
	ev1.ExternalID = "thread-prefill"
	r1 := e.turn(ev1)

	// Existing conversation: append after its latest message, no history rewrite.
	ev2 := e.event(e.ts.A, []llm.Message{asstMsg("prefill")}, "rest")
	ev2.ExternalID = "thread-prefill"
	r2 := e.turn(ev2)
	require.Nil(t, r2.NewConversation)
	require.Equal(t, r1.ConversationID, r2.ConversationID)
	require.False(t, r2.HistoryRewritten)
	require.Equal(t, []string{"assistant:prefill", "assistant:rest"}, texts(r2))
	require.Equal(t, ev1.OutputMessageID, *r2.NewMessages[0].ParentID)
	require.Equal(t, r1.NewMessages[1].PrefixHash, r2.NewMessages[0].PrefixHash)

	ev3 := e.event(e.ts.A, nil, "empty request")
	ev3.ExternalID = "thread-prefill"
	r3 := e.turn(ev3)
	require.Equal(t, r1.ConversationID, r3.ConversationID)
	require.False(t, r3.HistoryRewritten)
	require.Equal(t, ev2.OutputMessageID, *r3.NewMessages[0].ParentID)

	// No conversation: a new one.
	r4 := e.resolve(e.event(e.ts.A, nil, "x"))
	require.NotNil(t, r4.NewConversation)
	require.Equal(t, []string{"assistant:x"}, texts(r4))
	require.Nil(t, r4.NewMessages[0].ParentID)

	ev5 := e.event(e.ts.A, []llm.Message{asstMsg("only answer")}, "y")
	ev5.ExternalID = "thread-unknown"
	r5 := e.resolve(ev5)
	require.NotNil(t, r5.NewConversation)
	require.False(t, r5.HistoryRewritten)
}

func TestResolveContinuingOlderBranchIsNotAnchored(t *testing.T) {
	e := newResolveEnv(t)

	e.turn(e.event(e.ts.A, []llm.Message{sysMsg("s"), userMsg("u1")}, "a1"))
	ev2 := e.event(e.ts.A, []llm.Message{sysMsg("s"), userMsg("u1"), asstMsg("a1"), userMsg("u2")}, "a2")
	r2 := e.turn(ev2)

	// Branch B: u2 edited to u2b, then "继续" on B, which becomes the current branch.
	e.turn(e.event(e.ts.A, []llm.Message{sysMsg("s"), userMsg("u1"), asstMsg("a1"), userMsg("u2b")}, "a2b"))
	r5 := e.turn(e.event(e.ts.A, []llm.Message{
		sysMsg("s"), userMsg("u1"), asstMsg("a1"), userMsg("u2b"), asstMsg("a2b"), userMsg("继续"),
	}, "a3b"))
	require.Equal(t, []string{"user:继续", "assistant:a3b"}, texts(r5))

	// Back on branch A: the strict match u2 is off the current branch, so step 2a is skipped.
	req := []llm.Message{sysMsg("s"), userMsg("u1"), asstMsg("a1"), userMsg("u2"), asstMsg("a2"), userMsg("继续")}
	r6 := e.turn(e.event(e.ts.A, req, "a3"))
	require.Equal(t, r2.ConversationID, r6.ConversationID)
	require.False(t, r6.Anchored)
	require.Zero(t, r6.UnmatchedContextCount)
	require.Equal(t, []string{"user:继续", "assistant:a3"}, texts(r6))
	require.Equal(t, ev2.OutputMessageID, *r6.NewMessages[0].ParentID)
	require.NotEqual(t, r5.NewMessages[0].ID, r6.InputMessageID)
	require.Equal(t, r6.NewMessages[0].ID, r6.InputMessageID)
	require.Equal(t, PrefixHashes(req)[5], r6.NewMessages[0].PrefixHash)
}

// 开场哈希得到的会话号作为 ExternalID 时：system 提示词和注入的 <system-reminder> 相同、员工第一句不同的两段对话
// 各自成为一个会话；同一段对话的下一轮回到自己的会话。复现 deepseek-harness 请求 578 被并进 576 的情况。
func TestResolveOpeningThreadsKeepSharedPreambleApart(t *testing.T) {
	e := newResolveEnv(t)
	reminders := []llm.Message{
		userMsg("<system-reminder>session: cwd /p</system-reminder>"),
		userMsg("<system-reminder>skills: dsh-doc</system-reminder>"),
	}
	withThread := func(id string, msgs []llm.Message, out string) *Resolution {
		ev := e.event(e.ts.A, msgs, out)
		ev.ExternalID = id

		return e.turn(ev)
	}
	open := func(first string) []llm.Message {
		return append([]llm.Message{sysMsg("dsh sys"), userMsg(first)}, reminders...)
	}

	r1 := withThread("gn-a", open("翻译这篇文档"), "a1")
	r2 := withThread("gn-b", open("介绍一下dsh 插件"), "b1")
	require.NotEqual(t, r1.ConversationID, r2.ConversationID)
	require.NotNil(t, r2.NewConversation)
	require.False(t, r2.Anchored)

	next := append(open("翻译这篇文档"), asstMsg("a1"), userMsg("再翻一段"))
	r3 := withThread("gn-a", next, "a2")
	require.Equal(t, r1.ConversationID, r3.ConversationID)
	require.Equal(t, []string{"user:再翻一段", "assistant:a2"}, texts(r3))
}
