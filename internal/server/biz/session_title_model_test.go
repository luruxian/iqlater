// 职责: 验证模型生成会话标题的输出校验和调用流程：合并、去重、冷却、开关和日志。
// 关联文件:
//   internal/server/biz/session_title_model.go
//   internal/server/biz/session_title_pg_test.go
//   internal/server/biz/ri_ai_test.go

package biz

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/thread"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/log"
)

const longTitleQuestion = "现阶段，有什么投资组合可以获得稳健收益，不局限于人民币资产"

func TestParseModelTitles(t *testing.T) {
	asked := map[string]int{"1": 11, "2": 12, "3": 13, "4": 14}
	got, err := parseModelTitles("```json\n"+`{"titles":[
	 {"id":"1","title":"「Magpie 端口改为 3430」"},
	 {"id":"2","title":"<b>登录</b> [超时](http://evil.test)。"},
	 {"id":"3","title":"`+strings.Repeat("长", 61)+`"},
	 {"id":"4","title":"「登录」和「注册」"},
	 {"id":"9","title":"未请求"},{"id":"1","title":"重复"}]}`+"\n```", asked)
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.Equal(t, "Magpie 端口改为 3430", got[11])
	require.Equal(t, "登录 超时", got[12])
	require.Equal(t, "「登录」和「注册」", got[14])

	for _, content := range []string{"not json", `{"titles":[]}`, `{"titles":[{"id":"9","title":"未请求"}]}`} {
		_, err = parseModelTitles(content, asked)
		require.Error(t, err)
	}
}

type sentTitles struct {
	Sessions []struct{ ID, Question string }
}

func decodeSentTitles(t *testing.T, call AIAdvisorCall) sentTitles {
	t.Helper()

	var sent sentTitles
	require.NoError(t, json.Unmarshal([]byte(call.User), &sent))

	return sent
}

type titleModelFixture struct {
	*titleFixture
	up *riAIUpstream
	st *riAIState
	// asker sends the questions of question().
	asker int
}

// newTitleModelFixture enables the advisor for the department's company. The model answers "标题<id>" for every session.
func newTitleModelFixture(t *testing.T) *titleModelFixture {
	f := &titleModelFixture{titleFixture: newTitleFixture(t), up: newRIAIUpstream(t)}
	f.up.handle = func(call AIAdvisorCall) (*AIAdvisorReply, error) {
		var items []string
		for _, s := range decodeSentTitles(t, call).Sessions {
			items = append(items, fmt.Sprintf(`{"id":%q,"title":"标题%s"}`, s.ID, s.ID))
		}

		return riAIReply(`{"titles":[`+strings.Join(items, ",")+`]}`, 100, 10)
	}
	f.svc.aiStore = &riAIMemStore{}
	f.svc.aiChannels = &riAIFakeChannels{}
	f.svc.SetAIAdvisorCaller(f.up)
	f.st = f.svc.aiState(f.client.Project.GetX(f.ctx, f.projA).CompanyID)
	f.enable(true)

	asker, _ := f.member("asker@dept.test")
	f.asker = asker.ID

	return f
}

func (f *titleModelFixture) enable(on bool) {
	cfg := defaultRIAISettings()
	cfg.Enabled, cfg.ChannelID, cfg.Model, cfg.ContextWindow = on, 9, "test-model", 200000
	raw, err := json.Marshal(cfg)
	require.NoError(f.t, err)
	require.NoError(f.t, f.svc.aiStore.save(f.ctx, f.st.company, string(raw)))
	f.st.settingsChanged()
}

func (f *titleModelFixture) question(id, text string) *ent.Thread {
	return f.questionFrom(f.asker, id, text)
}

func (f *titleModelFixture) questionFrom(userID int, id, text string) *ent.Thread {
	th := f.thread(id)
	f.ask(th, trace.KindUser, callSpec{userID: userID, agent: "codex/1", body: titleQuestion(text)}, "")

	return th
}

func TestSessionTitleModel_Batch(t *testing.T) {
	f := newTitleModelFixture(t)
	a, b, c := f.question("a", longTitleQuestion+"A"), f.question("b", longTitleQuestion+"B"), f.question("c", longTitleQuestion+"C")

	got := f.refresh(f.ctx, a, b, c)
	require.Len(t, got, 3)
	require.EqualValues(t, 1, f.up.calls.Load())
	require.Equal(t, thread.TitleSourceModel, f.stored(a).TitleSource)
	require.False(t, f.session(f.ctx, a).TitlePending)

	call := f.up.sent[0]
	require.Equal(t, f.st.company, call.CompanyID)
	require.Contains(t, string(call.ResponseFormat.JSONSchema), `"titles"`)
	require.NotContains(t, call.System, longTitleQuestion)

	require.Equal(t, got, f.refresh(f.ctx, a, b, c))
	require.EqualValues(t, 1, f.up.calls.Load())
	require.Equal(t, 1, f.st.usageView(nil).CallsToday)
}

// The model could copy one question into another session's title, so members never share a call.
func TestSessionTitleModel_OneCallPerMember(t *testing.T) {
	f := newTitleModelFixture(t)
	other, _ := f.member("other@dept.test")
	threads := []*ent.Thread{
		f.question("mine-1", longTitleQuestion+"甲1"), f.questionFrom(other.ID, "theirs", longTitleQuestion+"乙"), f.question("mine-2", longTitleQuestion+"甲2"),
		// The senders of these are unknown, so they may be different people.
		f.questionFrom(0, "unknown-1", longTitleQuestion+"丙"), f.questionFrom(0, "unknown-2", longTitleQuestion+"丁"),
	}

	require.Len(t, f.refresh(f.ctx, threads...), 5)

	var sent []string
	for _, call := range f.up.sent {
		var names []string
		for _, s := range decodeSentTitles(t, call).Sessions {
			names = append(names, strings.TrimPrefix(s.Question, longTitleQuestion))
		}
		sent = append(sent, strings.Join(names, "+"))
	}
	require.ElementsMatch(t, []string{"甲1+甲2", "乙", "丙", "丁"}, sent)
	require.Zero(t, f.svc.aiInflight.Load())
}

// Claude Code's auto mode can put many of its own checks before the first question.
func TestSessionTitleModel_OpeningAfterManyClientRequests(t *testing.T) {
	f := newTitleModelFixture(t)
	th := f.thread("checks")
	for i := range 15 {
		f.ask(th, trace.KindUser, callSpec{at: time.Duration(i) * time.Second, body: ccSecurityCheckBody}, "")
	}
	require.Empty(t, f.refresh(f.ctx, th))
	require.Zero(t, f.up.calls.Load())

	f.ask(th, trace.KindUser, callSpec{at: time.Minute, body: titleQuestion(longTitleQuestion)}, "")
	f.refresh(f.ctx, th)
	require.EqualValues(t, 1, f.up.calls.Load())
	require.Equal(t, longTitleQuestion, decodeSentTitles(t, f.up.sent[0]).Sessions[0].Question)
}

func TestSessionTitleModel_UsesThreadOpening(t *testing.T) {
	f := newTitleModelFixture(t)
	th := f.thread("opening")
	f.ask(th, trace.KindUser, callSpec{at: -72 * time.Hour, agent: "codex/1", body: titleQuestion("最早的问题" + strings.Repeat("长", 400))}, "")
	f.ask(th, trace.KindUser, callSpec{agent: "codex/1", body: titleQuestion(longTitleQuestion)}, "")

	f.refresh(f.ctx, th)
	question := decodeSentTitles(t, f.up.sent[0]).Sessions[0].Question
	require.True(t, strings.HasPrefix(question, "最早的问题"))
	require.Equal(t, 301, len([]rune(question)))
}

func TestSessionTitleModel_ShortOrImageOnly(t *testing.T) {
	f := newTitleModelFixture(t)
	image := f.thread("image")
	f.ask(image, trace.KindUser, callSpec{agent: "codex/1", body: `{"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:x"}]}]}`}, "")

	for _, th := range []*ent.Thread{f.question("hi", "hi"), f.question("twenty", strings.Repeat("短", 20)), image} {
		require.Empty(t, f.refresh(f.ctx, th))
		require.False(t, f.session(f.ctx, th).TitlePending)
	}
	require.Zero(t, f.up.calls.Load())

	f.refresh(f.ctx, f.question("more", strings.Repeat("长", 21)))
	require.EqualValues(t, 1, f.up.calls.Load())
}

func TestSessionTitleModel_PrefersClientTitle(t *testing.T) {
	f := newTitleModelFixture(t)
	client := f.thread("client")
	f.ask(client, trace.KindUser, callSpec{body: ccTitleRequestBody}, titleReply("客户端标题"))
	f.ask(client, trace.KindUser, callSpec{at: time.Second, body: titleQuestion(longTitleQuestion)}, "")
	model := f.question("model", longTitleQuestion)

	require.Equal(t, map[int]string{client.ID: "客户端标题", model.ID: "标题1"}, f.refresh(f.ctx, client, model))
	require.Len(t, decodeSentTitles(t, f.up.sent[0]).Sessions, 1)
}

func TestSessionTitleModel_Disabled(t *testing.T) {
	f := newTitleModelFixture(t)
	th := f.question("disabled", longTitleQuestion)
	f.enable(false)
	require.Empty(t, f.refresh(f.ctx, th))
	require.Zero(t, f.up.calls.Load())
	require.Nil(t, f.stored(th).TitleCheckedAt)

	// Turning the advisor on takes effect on the next visit, without waiting for a cooldown.
	f.enable(true)
	require.Equal(t, "标题1", f.refresh(f.ctx, th)[th.ID])
}

func TestSessionTitleModel_FailureCooldown(t *testing.T) {
	f := newTitleModelFixture(t)
	th := f.question("failing", longTitleQuestion)
	answer := f.up.handle
	f.up.handle = func(AIAdvisorCall) (*AIAdvisorReply, error) { return nil, NewAIAdvisorCallError(500, errors.New("x")) }
	now := time.Now()
	f.st.now = func() time.Time { return now }

	require.Empty(t, f.refresh(f.ctx, th))
	require.True(t, f.session(f.ctx, th).TitlePending)
	f.up.handle = answer
	now = now.Add(9 * time.Minute)
	require.Empty(t, f.refresh(f.ctx, th))
	require.EqualValues(t, 1, f.up.calls.Load())

	now = now.Add(2 * time.Minute)
	require.Equal(t, "标题1", f.refresh(f.ctx, th)[th.ID])
}

func TestSessionTitleModel_PartialOutput(t *testing.T) {
	f := newTitleModelFixture(t)
	a, b := f.question("a", longTitleQuestion+"A"), f.question("b", longTitleQuestion+"B")
	f.up.handle = func(AIAdvisorCall) (*AIAdvisorReply, error) {
		return riAIReply(`{"titles":[{"id":"1","title":"只有一条"}]}`, 1, 1)
	}

	require.Equal(t, map[int]string{a.ID: "只有一条"}, f.refresh(f.ctx, a, b))
	require.Equal(t, map[int]string{a.ID: "只有一条"}, f.refresh(f.ctx, a, b))
	require.EqualValues(t, 1, f.up.calls.Load())
	require.Nil(t, f.stored(b).TitleCheckedAt)
}

func TestSessionTitleModel_Concurrent(t *testing.T) {
	f := newTitleModelFixture(t)
	th := f.question("tabs", longTitleQuestion)
	answer := f.up.handle
	f.up.handle = func(call AIAdvisorCall) (*AIAdvisorReply, error) {
		time.Sleep(50 * time.Millisecond)
		return answer(call)
	}

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			// Spread the starts so that some land right after the first call has finished.
			time.Sleep(time.Duration(i) * 10 * time.Millisecond)
			f.refresh(f.ctx, th)
		})
	}
	wg.Wait()

	require.EqualValues(t, 1, f.up.calls.Load())
	require.Equal(t, "标题1", f.stored(th).Title)
	require.Zero(t, f.svc.aiInflight.Load())
	require.Empty(t, f.st.inflight)
}

func TestSessionTitleModel_UnusableChannel(t *testing.T) {
	f := newTitleModelFixture(t)
	th := f.question("channel", longTitleQuestion)
	f.svc.aiChannels = &riAIFakeChannels{problem: AIAdvisorProblemChannelDisabled}

	require.Empty(t, f.refresh(f.ctx, th))
	require.Zero(t, f.up.calls.Load())
	require.Zero(t, f.st.usageView(nil).CallsToday)
}

func TestSessionTitleModel_LogsNoContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "titles.log")
	log.SetGlobalConfig(log.Config{Output: "file", File: log.FileConfig{Path: path}})
	t.Cleanup(func() { log.SetGlobalConfig(log.Config{}) })

	f := newTitleModelFixture(t)
	f.up.handle = func(AIAdvisorCall) (*AIAdvisorReply, error) { return riAIReply("REPLY-SENTINEL", 1, 1) }
	f.refresh(f.ctx, f.question("invalid", "QUESTION-SENTINEL "+longTitleQuestion))
	f.up.handle = func(AIAdvisorCall) (*AIAdvisorReply, error) {
		return nil, NewAIAdvisorCallError(500, errors.New("REPLY-SENTINEL"))
	}
	f.refresh(f.ctx, f.question("failed", "QUESTION-SENTINEL "+longTitleQuestion+"2"))
	require.EqualValues(t, 2, f.up.calls.Load())

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, 2, strings.Count(string(raw), "session title"))
	require.NotContains(t, string(raw), "SENTINEL")
}
