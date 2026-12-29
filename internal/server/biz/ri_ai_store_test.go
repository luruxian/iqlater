// 职责: 验证 AI 建议按轮次/会话存文件：指纹、定稿、读取规则、隔离、保留期、清空、路径安全与并发写。
// 关联文件:
//   internal/server/biz/ri_ai_store.go
//   internal/server/biz/ri_ai_advisor.go
//   internal/server/biz/ri_disk_index.go
// 注意事项: 用假归因与假上游，不需要数据库；时间用 riAIState.now 注入，文件 mtime 用 os.Chtimes 构造。

package biz

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/objects"
)

type riAICounters struct{ scope, att atomic.Int32 }

// riAIAdviseCounted runs advise with counters on the scope lookup and on attribution.
func riAIAdviseCounted(svc *RoundInsightService, ctx context.Context, req riAIRequest, att *RoundAttribution, mut func(*riAIScopeInfo), c *riAICounters) (*RoundAIAdvice, error) {
	scope := riAIFakeScope(att, mut)

	return svc.advise(ctx, req, func(ctx context.Context, anchor objects.GUID, session bool) (*riAIScopeInfo, error) {
		c.scope.Add(1)

		return scope(ctx, anchor, session)
	}, func(context.Context, objects.GUID, bool, *time.Time, *time.Time) (*RoundAttribution, error) {
		c.att.Add(1)

		return att, nil
	})
}

// riAIWaitCounted polls until the advice is neither pending nor stale.
func riAIWaitCounted(t *testing.T, svc *RoundInsightService, ctx context.Context, req riAIRequest, att *RoundAttribution, mut func(*riAIScopeInfo), c *riAICounters) *RoundAIAdvice {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for {
		a, err := riAIAdviseCounted(svc, ctx, req, att, mut, c)
		require.NoError(t, err)
		require.NotNil(t, a)

		if a.Status != RoundAIAdvicePending && !(a.Status == RoundAIAdviceReady && a.Stale) {
			return a
		}

		require.True(t, time.Now().Before(deadline), "advice never became fresh")
		time.Sleep(10 * time.Millisecond)
	}
}

func riAIRestart(svc *RoundInsightService) *RoundInsightService {
	next := &RoundInsightService{index: svc.index}
	next.aiStore = svc.aiStore

	return next
}

func riAIAdviceFiles(t *testing.T, index *riDiskIndex, kind string) []string {
	t.Helper()

	entries, err := os.ReadDir(filepath.Join(index.root, "advice", "c1", kind))
	if os.IsNotExist(err) {
		return nil
	}

	require.NoError(t, err)

	var names []string

	for _, e := range entries {
		names = append(names, e.Name())
	}

	return names
}

func riAIStored(t *testing.T, svc *RoundInsightService, req riAIRequest, att *RoundAttribution, mut func(*riAIScopeInfo)) (*riAIRecord, string) {
	t.Helper()

	info, err := riAIFakeScope(att, mut)(context.Background(), req.Anchor, req.Session)
	require.NoError(t, err)

	name := info.fileName(riAILanguage(req.Language))
	rec, _, ok := svc.index.loadAdvice(1, info.Kind, name, time.Now())
	require.True(t, ok, "no stored record")

	return rec, name
}

var riAIFinishedLongAgo = func(i *riAIScopeInfo) { i.AllDone, i.LastUpdated = true, time.Now().Add(-time.Hour) }

func TestRIAIStoreFinalRoundReopensWithoutAnalysis(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	att := riAISmallAtt(100000)

	var first riAICounters
	// Hold the upstream open so polling while the worker is running is not
	// dependent on CPU scheduling or the speed of the isolated database runner.
	release := make(chan struct{})
	up.handle = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		<-release
		riAIChatReply(w, riAIGoodContent, 100, 10)
	}
	func() {
		defer close(release)
		for range 3 {
			poll, err := riAIAdviseCounted(svc, ctx, riAITestScope, att, riAIFinishedLongAgo, &first)
			require.NoError(t, err)
			require.Equal(t, RoundAIAdvicePending, poll.Status)
		}
	}()

	got := riAIWaitCounted(t, svc, ctx, riAITestScope, att, riAIFinishedLongAgo, &first)
	require.Equal(t, RoundAIAdviceReady, got.Status)
	require.EqualValues(t, 1, up.calls.Load())
	require.EqualValues(t, 1, first.att.Load(), "attribution ran only while generating")
	require.GreaterOrEqual(t, int(first.scope.Load()), 4, "every poll is authorized")

	rec, name := riAIStored(t, svc, riAITestScope, att, riAIFinishedLongAgo)
	require.True(t, rec.Final)
	require.Equal(t, riAIPromptVersion, rec.PromptVersion)
	require.Equal(t, "en", rec.Language)
	require.Equal(t, riAIRecordVersion, rec.V)
	require.NotEmpty(t, rec.FP)
	require.Regexp(t, `^[0-9a-f]{32}\.adv$`, name)
	require.Equal(t, []string{name}, riAIAdviceFiles(t, svc.index, "round"))
	require.Empty(t, riAIAdviceFiles(t, svc.index, "session"))

	// The file is encrypted and holds neither the key nor readable advice.
	raw, err := os.ReadFile(filepath.Join(svc.index.root, "advice", "c1", "round", name))
	require.NoError(t, err)
	require.NotContains(t, string(raw), riAISentinelKey)
	require.NotContains(t, string(raw), "Stabilize")
	require.NotContains(t, string(raw), "gid://")

	// The legacy digest-hash blob cache is gone.
	root, err := os.ReadDir(svc.index.root)
	require.NoError(t, err)

	for _, e := range root {
		require.NotContains(t, e.Name(), "blob-advice")
	}

	// Reopen after a restart: no attribution, no model, same advice, not stale.
	restarted := riAIRestart(svc)

	var again riAICounters

	start := time.Now()
	reopened, err := riAIAdviseCounted(restarted, ctx, riAITestScope, att, riAIFinishedLongAgo, &again)
	require.NoError(t, err)
	require.Less(t, time.Since(start), time.Second)
	require.Equal(t, RoundAIAdviceReady, reopened.Status)
	require.False(t, reopened.Stale)
	require.Equal(t, got.Items, reopened.Items)
	require.Equal(t, got.Summary, reopened.Summary)
	require.EqualValues(t, 1, again.scope.Load())
	require.Zero(t, again.att.Load(), "TokenAttribution must not run for a stored round")
	require.EqualValues(t, 1, up.calls.Load())
}

func TestRIAIStoreNonFinalRoundRegeneratesWhenFingerprintMoves(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)

	var c riAICounters

	running := func(i *riAIScopeInfo) { i.AllDone, i.LastUpdated = false, time.Now() }

	first := riAIWaitCounted(t, svc, ctx, riAITestScope, riAISmallAtt(100000), running, &c)
	require.Equal(t, RoundAIAdviceReady, first.Status)

	rec, _ := riAIStored(t, svc, riAITestScope, riAISmallAtt(100000), running)
	require.False(t, rec.Final, "a round with an unfinished request is never final")

	// A new request arrived: the earlier advice is served as stale while a new one is produced.
	moved := riAISmallAtt(300000)

	stale, err := riAIAdviseCounted(svc, ctx, riAITestScope, moved, running, &c)
	require.NoError(t, err)
	require.Equal(t, RoundAIAdviceReady, stale.Status)
	require.True(t, stale.Stale)
	require.Equal(t, first.Items, stale.Items)

	fresh := riAIWaitCounted(t, svc, ctx, riAITestScope, moved, running, &c)
	require.False(t, fresh.Stale)
	require.EqualValues(t, 2, up.calls.Load())

	rec2, _ := riAIStored(t, svc, riAITestScope, moved, running)
	require.NotEqual(t, rec.FP, rec2.FP)
	require.Equal(t, 300000, rec2.CoveredInput)
	require.Len(t, riAIAdviceFiles(t, svc.index, "round"), 1, "one file per scope, overwritten")
}

func TestRIAIStoreFinalIsDecidedWhenWritten(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	st := svc.aiState(1)

	clock := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return clock }

	att := riAISmallAtt(100000)
	idle := func(minutes int) func(*riAIScopeInfo) {
		return func(i *riAIScopeInfo) {
			i.AllDone, i.LastUpdated = true, clock.Add(-time.Duration(minutes)*time.Minute)
		}
	}

	var c riAICounters

	// Finished 29 minutes ago: not final yet.
	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, riAITestScope, att, idle(29), &c).Status)

	rec, _ := riAIStored(t, svc, riAITestScope, att, idle(29))
	require.False(t, rec.Final)

	// The same content half an hour later: the fingerprint did not move, but a stored non-final record is
	// still current, and it is not turned final by reading.
	hit, _ := riAIAdviseCounted(svc, ctx, riAITestScope, att, idle(29), &c)
	require.False(t, hit.Stale)

	// Idle for 30 minutes and the fingerprint moved only by status/time: digest unchanged, so it is re-stamped final.
	clock = clock.Add(time.Hour)
	restamp := func(i *riAIScopeInfo) { idle(31)(i); i.CallsHash = "changed-rows" }
	stamped, err := riAIAdviseCounted(svc, ctx, riAITestScope, att, restamp, &c)
	require.NoError(t, err)
	require.False(t, stamped.Stale)
	require.EqualValues(t, 1, up.calls.Load(), "an identical digest never calls the model again")

	rec, _ = riAIStored(t, svc, riAITestScope, att, restamp)
	require.True(t, rec.Final)

	// Sessions are never final, however idle.
	sess := riAITestScope
	sess.Session = true

	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, sess, att, idle(600), &c).Status)

	srec, _ := riAIStored(t, svc, sess, att, idle(600))
	require.False(t, srec.Final)
}

func TestRIAIStoreFinalSurvivesPromptVersionChange(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	att := riAISmallAtt(100000)

	var c riAICounters

	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, riAITestScope, att, riAIFinishedLongAgo, &c).Status)

	rec, name := riAIStored(t, svc, riAITestScope, att, riAIFinishedLongAgo)
	require.True(t, rec.Final)

	// An older prompt generated this record, and the model setting changed since.
	rec.PromptVersion = "prompt-v0"
	require.True(t, svc.index.saveAdvice(1, riAIKindRound, name, rec))
	require.NoError(t, svc.SetPlatformAIAdvisorSettings(ctx, UpdatePlatformAIAdvisorSettingsInput{Model: ptr("another-model")}))

	restarted := riAIRestart(svc)

	var again riAICounters

	hit, err := riAIAdviseCounted(restarted, ctx, riAITestScope, att, riAIFinishedLongAgo, &again)
	require.NoError(t, err)
	require.Equal(t, RoundAIAdviceReady, hit.Status)
	require.False(t, hit.Stale)
	require.Zero(t, again.att.Load())
	require.EqualValues(t, 1, up.calls.Load())
}

func TestRIAIStoreLegacyAdviceIsNeverFinalOrStale(t *testing.T) {
	for _, moved := range []bool{false, true} {
		t.Run(fmt.Sprintf("fingerprintMoved=%t", moved), func(t *testing.T) {
			up := newRIAIUpstream(t)
			svc, ctx := newRIAIService(t, up)
			att := riAISmallAtt(100000)
			info, err := riAIFakeScope(att, riAIFinishedLongAgo)(ctx, riAITestScope.Anchor, false)
			require.NoError(t, err)
			name := info.fileName("en")
			rec := &riAIRecord{
				V: 2, FP: info.fingerprint(info.Count, true), Final: true, PromptVersion: "prompt-v3", Language: "en",
				GeneratedAt: time.Now(), CoveredInput: att.CoveredInput, Summary: "Estimated cost 80%", Items: json.RawMessage(`[{"share":0.8}]`),
			}
			if moved {
				rec.FP = "previous"
			}

			svc.aiState(1).writeRecord(svc.index, info.Kind, name, rec)
			require.Equal(t, []string{name}, riAIAdviceFiles(t, svc.index, info.Kind))
			_, _, ok := svc.index.loadAdvice(1, info.Kind, name, time.Now())
			require.False(t, ok, "incompatible disk record")

			pending, err := riAIAdviseWith(svc, ctx, riAITestScope, att, riAIFinishedLongAgo)
			require.NoError(t, err)
			require.Equal(t, RoundAIAdvicePending, pending.Status, "legacy memory entry must not bypass regeneration")
			require.Empty(t, pending.Summary)
			require.Empty(t, pending.Items)

			fresh := riAIWaitCounted(t, svc, ctx, riAITestScope, att, riAIFinishedLongAgo, &riAICounters{})
			require.Equal(t, RoundAIAdviceReady, fresh.Status)
			require.NotContains(t, fresh.Summary, "%")
			require.NotContains(t, string(fresh.Items), "share")
			require.EqualValues(t, 1, up.calls.Load())
			stored, _ := riAIStored(t, svc, riAITestScope, att, riAIFinishedLongAgo)
			require.Equal(t, riAIRecordVersion, stored.V)
			require.True(t, stored.Final)
		})
	}
}

func TestRIAIStoreNonFinalNeedsCurrentPromptVersion(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	att := riAISmallAtt(100000)
	running := func(i *riAIScopeInfo) { i.AllDone = false }

	var c riAICounters

	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, riAITestScope, att, running, &c).Status)

	rec, name := riAIStored(t, svc, riAITestScope, att, running)
	rec.PromptVersion = "prompt-v0"
	require.True(t, svc.index.saveAdvice(1, riAIKindRound, name, rec))

	restarted := riAIRestart(svc)

	var again riAICounters

	miss, err := riAIAdviseCounted(restarted, ctx, riAITestScope, att, running, &again)
	require.NoError(t, err)
	require.Equal(t, RoundAIAdvicePending, miss.Status, "an old-prompt record is a miss, not stale advice")
	require.NotZero(t, again.att.Load())

	fresh := riAIWaitCounted(t, restarted, ctx, riAITestScope, att, running, &again)
	require.Equal(t, RoundAIAdviceReady, fresh.Status)
	require.EqualValues(t, 2, up.calls.Load())

	rec, _ = riAIStored(t, svc, riAITestScope, att, running)
	require.Equal(t, riAIPromptVersion, rec.PromptVersion)
}

func TestRIAIStoreSessionStaleAndDebounce(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	st := svc.aiState(1)

	clock := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return clock }

	sess := riAITestScope
	sess.Session = true

	var c riAICounters

	first := riAIWaitCounted(t, svc, ctx, sess, riAISmallAtt(100000), nil, &c)
	require.Equal(t, RoundAIAdviceReady, first.Status)
	require.Equal(t, []string{}, append([]string{}, riAIAdviceFiles(t, svc.index, "round")...))
	require.Len(t, riAIAdviceFiles(t, svc.index, "session"), 1)

	// Same fingerprint: served from the store.
	hit, _ := riAIAdviseCounted(svc, ctx, sess, riAISmallAtt(100000), nil, &c)
	require.False(t, hit.Stale)

	// A small change inside the regenerate window: the earlier advice, stale, no model call.
	near, err := riAIAdviseCounted(svc, ctx, sess, riAISmallAtt(110000), nil, &c)
	require.NoError(t, err)
	require.True(t, near.Stale)
	require.Equal(t, first.Items, near.Items)
	require.EqualValues(t, 1, up.calls.Load())

	// A large change regenerates; the earlier advice stays visible meanwhile.
	far, _ := riAIAdviseCounted(svc, ctx, sess, riAISmallAtt(200000), nil, &c)
	require.True(t, far.Stale)
	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, sess, riAISmallAtt(200000), nil, &c).Status)
	require.EqualValues(t, 2, up.calls.Load())

	// After the window a small change regenerates as well.
	clock = clock.Add(11 * time.Minute)

	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, sess, riAISmallAtt(205000), nil, &c).Status)
	require.EqualValues(t, 3, up.calls.Load())
}

func TestRIAIStoreScopesDoNotOverwriteEachOther(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)

	// Round files ignore the viewer and keep inspect apart.
	base := &riAIScopeInfo{Company: 1, Project: 1, Kind: riAIKindRound, Identity: "round:5:9", Viewer: "u1"}
	other := *base
	other.Viewer = "u2"
	require.Equal(t, base.fileName("en"), other.fileName("en"), "everyone allowed to see a round shares its advice")

	inspect := *base
	inspect.Inspect = true
	require.NotEqual(t, base.fileName("en"), inspect.fileName("en"))
	require.NotEqual(t, base.fileName("en"), base.fileName("zh-CN"))
	require.NotEqual(t, base.fileName("en"), (&riAIScopeInfo{Project: 2, Kind: riAIKindRound, Identity: "round:5:9"}).fileName("en"))
	require.NotEqual(t, base.fileName("en"), (&riAIScopeInfo{Company: 1, Project: 1, Kind: riAIKindRound, Identity: "round:5:10"}).fileName("en"))

	// Session files are per viewer.
	s1 := &riAIScopeInfo{Company: 1, Project: 1, Kind: riAIKindSession, Identity: "thread:3:codex:7:false", Viewer: "1:0:0:0"}
	s2 := *s1
	s2.Viewer = "2:0:0:0"
	require.NotEqual(t, s1.fileName("en"), s2.fileName("en"))
	require.NotEqual(t, s1.fileName("en"), (&riAIScopeInfo{Company: 1, Project: 1, Kind: riAIKindRound, Identity: s1.Identity, Viewer: s1.Viewer}).fileName("en"))

	// End to end: two viewers of one session and an inspector each keep their own file.
	sess := riAITestScope
	sess.Session = true
	att := riAISmallAtt(100000)

	var c riAICounters

	for _, viewer := range []string{"1:0:0:0", "2:0:0:0"} {
		viewer := viewer
		require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, sess, att, func(i *riAIScopeInfo) { i.Viewer = viewer }, &c).Status)
	}

	require.Len(t, riAIAdviceFiles(t, svc.index, "session"), 2)

	inspecting := riAISmallAtt(100000)
	inspecting.CanInspect = true
	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, riAITestScope, att, nil, &c).Status)
	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, riAITestScope, inspecting, nil, &c).Status)
	require.Len(t, riAIAdviceFiles(t, svc.index, "round"), 2)
}

func TestRIAIFingerprint(t *testing.T) {
	at := time.Date(2026, 3, 1, 12, 30, 15, 0, time.UTC)
	calls := []riAttributionCall{
		{round: objects.GUID{ID: 1}, call: &riCall{req: &ent.Request{ID: 1}, start: at.Add(10 * time.Second)}},
		{round: objects.GUID{ID: 2}, call: &riCall{req: &ent.Request{ID: 2}, start: at.Add(time.Minute)}},
	}
	window := func(since time.Time) *riAIScopeInfo {
		selected, _ := riAttributionWindow(calls, &since, nil)
		return riAIScopeFromCalls(selected, "thread:1", true)
	}
	info := window(at)
	base := info.fingerprint(2, true)
	require.Equal(t, base, window(at.Add(-time.Minute)).fingerprint(2, true))
	require.NotEqual(t, base, window(at.Add(20*time.Second)).fingerprint(1, true))
	require.NotEqual(t, base, info.fingerprint(2, false), "SendNames is part of it")

	inspect := *info
	inspect.Inspect = true
	require.NotEqual(t, base, inspect.fingerprint(2, true))
	calls[1].round = calls[0].round
	require.NotEqual(t, base, window(at).fingerprint(2, true), "regrouping changes the fingerprint")
}

func TestRIAIAdviceWindowIsolation(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	req := riAITestScope
	req.Session = true
	att := riAISmallAtt(100000)
	scope := func(ids ...int) func(*riAIScopeInfo) {
		return func(i *riAIScopeInfo) {
			var calls []riAttributionCall
			for _, id := range ids {
				calls = append(calls, riAttributionCall{round: objects.GUID{ID: id}, call: &riCall{req: &ent.Request{ID: id, ProjectID: 1}}})
			}
			*i = *riAIScopeFromCalls(calls, i.Identity, true)
			i.Company = 1
		}
	}
	var c riAICounters
	first := riAIWaitCounted(t, svc, ctx, req, att, scope(1, 2), &c)
	require.Equal(t, RoundAIAdviceReady, first.Status)
	empty, err := riAIAdviseWith(svc, ctx, req, &RoundAttribution{}, scope())
	require.NoError(t, err)
	require.Equal(t, RoundAIAdviceIneligible, empty.Status)
	require.Empty(t, empty.Items)
	// Identical aggregate metrics and digest must not let a narrower or disjoint window inherit evidence.
	for _, changed := range []func(*riAIScopeInfo){scope(1), scope(3), scope(4, 5)} {
		miss, err := riAIAdviseWith(svc, ctx, req, att, changed)
		require.NoError(t, err)
		require.Equal(t, RoundAIAdvicePending, miss.Status)
		require.Empty(t, miss.Items)
		require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, req, att, changed, &c).Status)
	}
	riAIPatch(t, svc, func(cfg *riAISettings) { cfg.SendNames = !cfg.SendNames })
	miss, err := riAIAdviseWith(svc, ctx, req, att, scope(4, 5, 6))
	require.NoError(t, err)
	require.Equal(t, RoundAIAdvicePending, miss.Status)
	require.Empty(t, miss.Items)
	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, req, att, scope(4, 5, 6), &c).Status)
	require.EqualValues(t, 5, up.calls.Load())
}

func TestRIAIAdviceLateWorker(t *testing.T) {
	for _, mode := range []string{"newer", "purge", "disable"} {
		t.Run(mode, func(t *testing.T) {
			up := newRIAIUpstream(t)
			svc, ctx := newRIAIService(t, up)
			riAIPatch(t, svc, func(cfg *riAISettings) {
				cfg.Concurrency = 2
				if mode == "disable" {
					cfg.Concurrency = 1
				}
			})
			started, release := make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			up.handle = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				if up.calls.Load() == 1 {
					close(started)
					<-release
				}
				riAIChatReply(w, riAIGoodContent, 100, 10)
			}
			req := riAITestScope
			req.Session = true
			_, err := riAIAdviseAtt(svc, ctx, req, riAISmallAtt(100000))
			require.NoError(t, err)
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("upstream did not start")
			}
			newer := riAISmallAtt(300000)
			switch mode {
			case "newer":
				require.Equal(t, RoundAIAdviceReady, riAIWait(t, svc, ctx, req, newer).Status)
			case "purge":
				_, err := svc.PurgePlatformAIAdvice(ctx)
				require.NoError(t, err)
			case "disable":
				_, err := riAIAdviseAtt(svc, ctx, req, newer)
				require.NoError(t, err)
				riAIPatch(t, svc, func(cfg *riAISettings) { cfg.Enabled = false })
			}
			unblock()
			st := svc.aiState(1)
			require.Eventually(t, func() bool {
				st.storeMu.Lock()
				defer st.storeMu.Unlock()
				return len(st.writers) == 0
			}, 5*time.Second, time.Millisecond)
			if mode != "newer" {
				require.Empty(t, riAIAdviceFiles(t, svc.index, riAIKindSession))
				require.Zero(t, st.cache.Len())
				require.EqualValues(t, 1, up.calls.Load())
				return
			}
			for _, view := range []*RoundInsightService{svc, riAIRestart(svc)} {
				hit, err := riAIAdviseAtt(view, ctx, req, newer)
				require.NoError(t, err)
				require.Equal(t, RoundAIAdviceReady, hit.Status)
				require.False(t, hit.Stale)
			}
			require.EqualValues(t, 2, up.calls.Load())
		})
	}
}

func TestRIAIScopeFromCalls(t *testing.T) {
	t0 := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	mk := func(id int, status request.Status, updated time.Time) riAttributionCall {
		return riAttributionCall{call: &riCall{req: &ent.Request{ID: id, ProjectID: 7, TraceID: 3, Status: status, UpdatedAt: updated}}}
	}

	done := []riAttributionCall{mk(1, request.StatusCompleted, t0), mk(2, request.StatusFailed, t0.Add(time.Minute)), mk(3, request.StatusCanceled, t0.Add(2*time.Minute))}
	info := riAIScopeFromCalls(done, "round:3:1", false)
	require.True(t, info.AllDone)
	require.Equal(t, 7, info.Project)
	require.Equal(t, riAIKindRound, info.Kind)
	require.Equal(t, t0.Add(2*time.Minute), info.LastUpdated)

	require.False(t, info.final(t0.Add(2*time.Minute+29*time.Minute)))
	require.True(t, info.final(t0.Add(2*time.Minute+riAIFinalIdle)))

	for _, status := range []request.Status{request.StatusPending, request.StatusProcessing} {
		open := append(append([]riAttributionCall{}, done...), mk(4, status, t0))
		openInfo := riAIScopeFromCalls(open, "round:3:1", false)
		require.False(t, openInfo.AllDone, status)
		require.False(t, openInfo.final(t0.Add(48*time.Hour)), status)
		require.NotEqual(t, info.CallsHash, openInfo.CallsHash)
	}

	// A touched row or a changed status moves the hash.
	changed := []riAttributionCall{mk(1, request.StatusCompleted, t0.Add(time.Second)), done[1], done[2]}
	require.NotEqual(t, info.CallsHash, riAIScopeFromCalls(changed, "round:3:1", false).CallsHash)
	require.Equal(t, info.CallsHash, riAIScopeFromCalls(done, "other", false).CallsHash, "the hash is of the rows only")

	session := riAIScopeFromCalls(done, "thread:1", true)
	require.Equal(t, riAIKindSession, session.Kind)
	require.False(t, session.final(t0.Add(48*time.Hour)), "a session is never final")
}

func TestRIAIStoreRetentionAndPrune(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	att := riAISmallAtt(100000)

	var c riAICounters

	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, riAITestScope, att, riAIFinishedLongAgo, &c).Status)

	_, name := riAIStored(t, svc, riAITestScope, att, riAIFinishedLongAgo)
	path := filepath.Join(svc.index.root, "advice", "c1", "round", name)

	old := time.Now().Add(-riAIAdviceRetention - time.Hour)
	require.NoError(t, os.Chtimes(path, old, old))

	// Past the retention the file is ignored, even for a final record.
	_, _, ok := svc.index.loadAdvice(1, riAIKindRound, name, time.Now())
	require.False(t, ok)

	restarted := riAIRestart(svc)

	var again riAICounters

	miss, err := riAIAdviseCounted(restarted, ctx, riAITestScope, att, riAIFinishedLongAgo, &again)
	require.NoError(t, err)
	require.Equal(t, RoundAIAdvicePending, miss.Status)
	require.NotZero(t, again.att.Load())
	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, restarted, ctx, riAITestScope, att, riAIFinishedLongAgo, &again).Status)
	require.EqualValues(t, 2, up.calls.Load())

	// prune deletes expired .adv files of both kinds and nothing else.
	rest := riAIAdviceFiles(t, svc.index, "round")
	require.Len(t, rest, 1)

	oldRound := filepath.Join(svc.index.root, "advice", "c1", "round", strings.Repeat("a", 32)+".adv")
	oldSession := filepath.Join(svc.index.root, "advice", "c1", "session", strings.Repeat("b", 32)+".adv")
	foreign := filepath.Join(svc.index.root, "advice", "c1", "round", "notes.txt")
	dirNamedAdv := filepath.Join(svc.index.root, "advice", "c1", "round", strings.Repeat("c", 32)+".adv")

	require.NoError(t, os.MkdirAll(filepath.Dir(oldSession), 0o700))
	require.NoError(t, os.WriteFile(oldRound, []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(oldSession, []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(foreign, []byte("x"), 0o600))
	require.NoError(t, os.MkdirAll(dirNamedAdv, 0o700))

	for _, p := range []string{oldRound, oldSession, foreign, dirNamedAdv} {
		require.NoError(t, os.Chtimes(p, old, old))
	}

	svc.index.mu.Lock()
	svc.index.nextCleanup = time.Time{}
	svc.index.mu.Unlock()
	require.True(t, svc.index.pruneDue())

	svc.index.prune()

	require.NoFileExists(t, oldRound)
	require.NoFileExists(t, oldSession)
	require.FileExists(t, foreign)
	require.DirExists(t, dirNamedAdv)
	require.FileExists(t, filepath.Join(svc.index.root, "advice", "c1", "round", rest[0]), "a fresh file stays")
	require.False(t, svc.index.pruneDue(), "prune is throttled")
}

func TestRIAIStoreTouchIsThrottled(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	att := riAISmallAtt(100000)

	var c riAICounters

	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, riAITestScope, att, riAIFinishedLongAgo, &c).Status)

	_, name := riAIStored(t, svc, riAITestScope, att, riAIFinishedLongAgo)
	path := filepath.Join(svc.index.root, "advice", "c1", "round", name)

	clock := time.Now().Truncate(time.Second)
	aged := clock.Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(path, aged, aged))

	restarted := riAIRestart(svc)
	restarted.aiState(1).now = func() time.Time { return clock }

	mtime := func() time.Time {
		st, err := os.Stat(path)
		require.NoError(t, err)

		return st.ModTime()
	}

	var again riAICounters

	_, err := riAIAdviseCounted(restarted, ctx, riAITestScope, att, riAIFinishedLongAgo, &again)
	require.NoError(t, err)
	require.WithinDuration(t, clock, mtime(), 2*time.Second, "the first read after two idle hours refreshes the retention")

	// A second read inside the hour does not write the file again.
	marker := clock.Add(-10 * time.Minute)
	require.NoError(t, os.Chtimes(path, marker, marker))

	_, err = riAIAdviseCounted(restarted, ctx, riAITestScope, att, riAIFinishedLongAgo, &again)
	require.NoError(t, err)
	require.WithinDuration(t, marker, mtime(), 2*time.Second)

	// An hour later it is due again.
	clock = clock.Add(riAITouchEvery + time.Minute)
	restarted.aiState(1).now = func() time.Time { return clock }

	_, err = riAIAdviseCounted(restarted, ctx, riAITestScope, att, riAIFinishedLongAgo, &again)
	require.NoError(t, err)
	require.WithinDuration(t, clock, mtime(), 2*time.Second)
}

func TestRIAIStoreRejectsUnsafePaths(t *testing.T) {
	index := newRIAITestIndex(t)
	rec := &riAIRecord{V: riAIRecordVersion, FP: "fp", PromptVersion: riAIPromptVersion, GeneratedAt: time.Now(), Items: json.RawMessage(`[]`)}
	good := strings.Repeat("a", 32) + ".adv"

	require.True(t, index.saveAdvice(1, riAIKindRound, good, rec))

	for _, name := range []string{"../x.adv", `..\x.adv`, "a/b.adv", "abc.adv", strings.Repeat("A", 32) + ".adv", strings.Repeat("a", 32) + ".idx", "", strings.Repeat("a", 31) + "/.adv"} {
		require.False(t, index.saveAdvice(1, riAIKindRound, name, rec), name)

		_, _, ok := index.loadAdvice(1, riAIKindRound, name, time.Now())
		require.False(t, ok, name)
	}

	require.False(t, index.saveAdvice(1, "../round", good, rec))
	require.False(t, index.saveAdvice(1, "other", good, rec))
	require.Equal(t, []string{good}, riAIAdviceFiles(t, index, "round"))

	// A wrong AEAD binding (file copied under another name) does not decrypt.
	copyName := strings.Repeat("b", 32) + ".adv"
	data, err := os.ReadFile(filepath.Join(index.root, "advice", "c1", "round", good))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(index.root, "advice", "c1", "round", copyName), data, 0o600))

	_, _, ok := index.loadAdvice(1, riAIKindRound, copyName, time.Now())
	require.False(t, ok)

	// Oversized records are refused.
	huge := *rec
	huge.Summary = strings.Repeat("x", riAIRecordMax+10)
	require.False(t, index.saveAdvice(1, riAIKindRound, strings.Repeat("d", 32)+".adv", &huge))

	// A nil index is a quiet miss.
	var none *riDiskIndex

	_, _, ok = none.loadAdvice(1, riAIKindRound, good, time.Now())
	require.False(t, ok)
	require.False(t, none.saveAdvice(1, riAIKindRound, good, rec))
}

func TestRIAIStoreRefusesSymlinks(t *testing.T) {
	index := newRIAITestIndex(t)
	rec := &riAIRecord{V: riAIRecordVersion, FP: "fp", PromptVersion: riAIPromptVersion, GeneratedAt: time.Now(), Items: json.RawMessage(`[]`)}
	name := strings.Repeat("a", 32) + ".adv"

	// A symlinked file is not followed.
	require.True(t, index.saveAdvice(1, riAIKindRound, name, rec))

	outside := filepath.Join(t.TempDir(), "outside.adv")
	data, err := os.ReadFile(filepath.Join(index.root, "advice", "c1", "round", name))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(outside, data, 0o600))

	linkName := strings.Repeat("e", 32) + ".adv"
	// Same AEAD binding is needed for a decryptable copy, so link under the original name.
	require.NoError(t, os.Remove(filepath.Join(index.root, "advice", "c1", "round", name)))

	if err := os.Symlink(outside, filepath.Join(index.root, "advice", "c1", "round", name)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	_, _, ok := index.loadAdvice(1, riAIKindRound, name, time.Now())
	require.False(t, ok, "a symlinked advice file is a miss")

	// A symlinked directory is refused for reads and writes, and nothing lands in its target.
	require.NoError(t, os.Remove(filepath.Join(index.root, "advice", "c1", "round", name)))
	require.NoError(t, os.Remove(filepath.Join(index.root, "advice", "c1", "round")))

	target := t.TempDir()
	require.NoError(t, os.Symlink(target, filepath.Join(index.root, "advice", "c1", "round")))

	require.False(t, index.saveAdvice(1, riAIKindRound, linkName, rec))

	entries, err := os.ReadDir(target)
	require.NoError(t, err)
	require.Empty(t, entries)

	_, ok2 := index.adviceDir(1, riAIKindRound, true)
	require.False(t, ok2)
	require.Zero(t, index.removeAdvice(0, 0, time.Now()))
}

func TestRIAIPurgePlatformAIAdvice(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	att := riAISmallAtt(100000)

	var c riAICounters

	sess := riAITestScope
	sess.Session = true

	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, riAITestScope, att, riAIFinishedLongAgo, &c).Status)
	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, sess, att, nil, &c).Status)

	other := riAITestScope
	other.Anchor.ID = 5

	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, other, att, nil, &c).Status)

	keep := filepath.Join(svc.index.root, "advice", "c1", "round", "keep.txt")
	require.NoError(t, os.WriteFile(keep, []byte("x"), 0o600))

	// Only a platform admin may purge.
	_, err := svc.PurgePlatformAIAdvice(context.Background())
	require.Error(t, err)

	_, err = svc.PurgePlatformAIAdvice(contexts.WithUser(context.Background(), &ent.User{}))
	require.Error(t, err)
	require.Len(t, riAIAdviceFiles(t, svc.index, "round"), 3, "a denied purge deletes nothing")

	n, err := svc.PurgePlatformAIAdvice(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, n)
	require.Equal(t, []string{"keep.txt"}, riAIAdviceFiles(t, svc.index, "round"))
	require.Empty(t, riAIAdviceFiles(t, svc.index, "session"))

	// The memory copies are gone too: the next read misses and regenerates.
	var again riAICounters

	miss, err := riAIAdviseCounted(svc, ctx, riAITestScope, att, riAIFinishedLongAgo, &again)
	require.NoError(t, err)
	require.Equal(t, RoundAIAdvicePending, miss.Status)
	require.NotZero(t, again.att.Load())

	// Let the regeneration finish (it writes one file), then purge again.
	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, riAITestScope, att, riAIFinishedLongAgo, &again).Status)

	n, err = svc.PurgePlatformAIAdvice(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)

	// Without a private directory there is nothing to delete.
	bare := &RoundInsightService{}
	bare.aiStore = &riAIMemStore{}

	n, err = bare.PurgePlatformAIAdvice(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestRIAIStoreConcurrentWritesStayIntact(t *testing.T) {
	index := newRIAITestIndex(t)
	name := strings.Repeat("a", 32) + ".adv"

	var wg sync.WaitGroup

	for i := 0; i < 24; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			rec := &riAIRecord{V: riAIRecordVersion, FP: fmt.Sprintf("fp-%d", i), PromptVersion: riAIPromptVersion, GeneratedAt: time.Now(), Summary: strings.Repeat("s", 1000+i), Items: json.RawMessage(`[{"id":"a1"}]`)}
			index.saveAdvice(1, riAIKindRound, name, rec)
			index.loadAdvice(1, riAIKindRound, name, time.Now())
		}()
	}

	wg.Wait()

	rec, _, ok := index.loadAdvice(1, riAIKindRound, name, time.Now())
	require.True(t, ok, "the file is always one complete record")
	require.True(t, strings.HasPrefix(rec.FP, "fp-"))
	require.Len(t, rec.Summary, 1000+mustAtoi(t, strings.TrimPrefix(rec.FP, "fp-")))
	require.Equal(t, []string{name}, riAIAdviceFiles(t, index, "round"), "no temporary files are left behind")
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()

	var n int
	_, err := fmt.Sscan(s, &n)
	require.NoError(t, err)

	return n
}

func TestRIAIStoreDigestUnchangedDoesNotCallModel(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	att := riAISmallAtt(100000)

	var c riAICounters

	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, riAITestScope, att, nil, &c).Status)

	// A row was touched (new fingerprint) but the analysis is identical: no second call, not stale.
	touched := func(i *riAIScopeInfo) { i.CallsHash = "touched" }

	got, err := riAIAdviseCounted(svc, ctx, riAITestScope, att, touched, &c)
	require.NoError(t, err)
	require.Equal(t, RoundAIAdviceReady, got.Status)
	require.False(t, got.Stale)
	require.EqualValues(t, 1, up.calls.Load())

	rec, _ := riAIStored(t, svc, riAITestScope, att, touched)
	require.NotEmpty(t, rec.FP)

	// And the stored record now answers for the new fingerprint without attribution.
	var again riAICounters

	hit, _ := riAIAdviseCounted(svc, ctx, riAITestScope, att, touched, &again)
	require.False(t, hit.Stale)
	require.Zero(t, again.att.Load())
}

func TestRIAIStoreInvisibleTargetAndDisabled(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	att := riAISmallAtt(100000)

	// A scope the caller cannot see stays invisible: nothing is read, nothing is called.
	got, err := svc.advise(ctx, riAITestScope, func(context.Context, objects.GUID, bool) (*riAIScopeInfo, error) { return nil, nil },
		func(context.Context, objects.GUID, bool, *time.Time, *time.Time) (*RoundAttribution, error) {
			t.Fatal("attribution must not run")

			return nil, nil
		})
	require.NoError(t, err)
	require.Nil(t, got)

	var c riAICounters

	require.Equal(t, RoundAIAdviceReady, riAIWaitCounted(t, svc, ctx, riAITestScope, att, riAIFinishedLongAgo, &c).Status)

	// Turned off by the platform: stored advice is not shown.
	riAIPatch(t, svc, func(cfg *riAISettings) { cfg.Enabled = false })

	off, err := riAIAdviseCounted(svc, ctx, riAITestScope, att, riAIFinishedLongAgo, &c)
	require.NoError(t, err)
	require.Equal(t, RoundAIAdviceDisabled, off.Status)
}
