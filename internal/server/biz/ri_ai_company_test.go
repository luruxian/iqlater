// 职责: 验证 Token 诊断的设置、熔断、并发、用量和诊断文件按公司互相隔离。
// 关联文件:
//   internal/server/biz/ri_ai_advisor.go
//   internal/server/biz/ri_ai_store.go
//   internal/server/biz/ri_ai_settings.go
//   internal/server/biz/ri_ai_test.go

package biz

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/contexts"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/pkg/pgtest"
)

// riAICopySettings gives company 2 the settings of company 1.
func riAICopySettings(t *testing.T, svc *RoundInsightService) {
	t.Helper()

	cfg, err := svc.aiSettings(context.Background(), 1)
	require.NoError(t, err)

	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, svc.aiStore.save(context.Background(), 2, string(raw)))
}

func riAIInCompany2(i *riAIScopeInfo) { i.Company, i.Project = 2, 2 }

func riAIAnchor(id int) riAIRequest {
	req := riAITestScope
	req.Anchor.ID = id

	return req
}

func TestRIAICompanyIsolation(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	riAICopySettings(t, svc)

	require.Equal(t, RoundAIAdviceReady, riAIWait(t, svc, ctx, riAITestScope, riAISmallAtt(100000)).Status)
	require.Len(t, riAIAdviceFiles(t, svc.index, riAIKindRound), 1)

	one, two := svc.aiState(1), svc.aiState(2)
	require.NotSame(t, one, two)
	require.Same(t, one, svc.aiState(1))

	up.handle = func(w http.ResponseWriter, _ *http.Request, _ []byte) { w.WriteHeader(http.StatusInternalServerError) }

	var c riAICounters
	for i := range riAIBreakerThreshold {
		got := riAIWaitCounted(t, svc, ctx, riAIAnchor(100+i), riAISmallAtt(100000), riAIInCompany2, &c)
		require.Equal(t, riAIReasonUpstream, got.Reason)
	}

	require.True(t, two.breakerOpen())
	require.False(t, one.breakerOpen())
	require.Equal(t, 1, one.usageView(svc.index, time.Now()).CallsToday)
	require.Equal(t, riAIBreakerThreshold, two.usageView(svc.index, time.Now()).CallsToday)

	// The persisted day is per company too.
	restarted := riAIRestart(svc)
	require.Equal(t, 1, restarted.aiState(1).usageView(svc.index, time.Now()).CallsToday)
	require.Equal(t, riAIBreakerThreshold, restarted.aiState(2).usageView(svc.index, time.Now()).CallsToday)

	epoch, cached := one.epoch, one.cache.Len()
	before, err := svc.aiSettings(ctx, 1)
	require.NoError(t, err)

	ctx2 := contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: 2})
	require.NoError(t, svc.SetPlatformAIAdvisorSettings(ctx2, UpdatePlatformAIAdvisorSettingsInput{Model: ptr("other-model")}))

	after, err := svc.aiSettings(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, before, after)

	changed, err := svc.aiSettings(ctx, 2)
	require.NoError(t, err)
	require.Equal(t, "other-model", changed.Model)
	require.False(t, two.breakerOpen(), "new settings reset the breaker of their own company")
	require.Equal(t, epoch, one.epoch)
	require.Equal(t, cached, one.cache.Len())

	rec := &riAIRecord{V: riAIRecordVersion, FP: "fp", Items: json.RawMessage(`[]`)}
	require.True(t, svc.index.saveAdvice(2, riAIKindRound, strings.Repeat("a", 32)+".adv", rec))

	n, err := svc.PurgePlatformAIAdvice(ctx2)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Len(t, riAIAdviceFiles(t, svc.index, riAIKindRound), 1)
	require.Equal(t, epoch, one.epoch)
}

func TestRIAICompanyConcurrency(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	riAIPatch(t, svc, func(c *riAISettings) { c.Concurrency = 1 })
	riAICopySettings(t, svc)

	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()

	up.handle = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		<-release
		riAIChatReply(w, riAIGoodContent, 100, 10)
	}

	att := riAISmallAtt(100000)
	for _, req := range []riAIRequest{riAIAnchor(1), riAIAnchor(2)} {
		_, err := riAIAdviseAtt(svc, ctx, req, att)
		require.NoError(t, err)
	}

	_, err := riAIAdviseWith(svc, ctx, riAIAnchor(3), att, riAIInCompany2)
	require.NoError(t, err)

	require.Eventually(t, func() bool { return up.active.Load() == 2 }, 5*time.Second, 5*time.Millisecond, "one call per company")
	time.Sleep(150 * time.Millisecond)
	require.EqualValues(t, 2, up.active.Load(), "the second call of company 1 waits")

	unblock()
	require.Equal(t, RoundAIAdviceReady, riAIWait(t, svc, ctx, riAIAnchor(1), att).Status)
	require.Equal(t, RoundAIAdviceReady, riAIWait(t, svc, ctx, riAIAnchor(2), att).Status)
	require.EqualValues(t, 3, up.calls.Load())
	require.Eventually(t, func() bool { return svc.aiInflight.Load() == 0 }, 5*time.Second, 5*time.Millisecond)
}

func TestRIAIGlobalInflightLimit(t *testing.T) {
	up := newRIAIUpstream(t)
	svc, ctx := newRIAIService(t, up)
	riAIPatch(t, svc, func(c *riAISettings) { c.Concurrency = 1 })
	riAICopySettings(t, svc)

	step := make(chan struct{})
	stop := sync.OnceFunc(func() { close(step) })
	defer stop()

	up.handle = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		<-step
		riAIChatReply(w, riAIGoodContent, 100, 10)
	}

	att := riAISmallAtt(100000)
	for i := range riAIMaxInflight {
		_, err := riAIAdviseAtt(svc, ctx, riAIAnchor(1000+i), att)
		require.NoError(t, err)
	}

	require.EqualValues(t, riAIMaxInflight, svc.aiInflight.Load())

	flights := func() int {
		st := svc.aiState(2)
		st.mu.Lock()
		defer st.mu.Unlock()

		return len(st.inflight)
	}

	_, err := riAIAdviseWith(svc, ctx, riAIAnchor(5), att, riAIInCompany2)
	require.NoError(t, err)
	require.Zero(t, flights())
	require.EqualValues(t, riAIMaxInflight, svc.aiInflight.Load(), "a refused task gives its slot back")

	step <- struct{}{}
	require.Eventually(t, func() bool { return svc.aiInflight.Load() < riAIMaxInflight }, 5*time.Second, 5*time.Millisecond)

	_, err = riAIAdviseWith(svc, ctx, riAIAnchor(5), att, riAIInCompany2)
	require.NoError(t, err)
	require.Equal(t, 1, flights())

	stop()
	require.Eventually(t, func() bool { return svc.aiInflight.Load() == 0 }, 20*time.Second, 10*time.Millisecond)
}

func TestRIAIScopeCompanyFromProject(t *testing.T) {
	client := pgtest.NewClient(t)
	t.Cleanup(func() { client.Close() })

	traces, _ := setupTestTraceService(t, client)
	svc := NewRoundInsightService(client, traces.requestService)
	ctx := authz.WithTestBypass(ent.NewContext(context.Background(), client))

	client.Company.Create().SetName("First").SaveX(ctx)
	owner := client.Company.Create().SetName("Second").SaveX(ctx)
	ctx = contexts.WithCompany(ctx, contexts.CompanyScope{CompanyID: owner.ID})
	project := client.Project.Create().SetName("dept").SaveX(ctx)
	ctx = contexts.WithProjectID(ctx, project.ID)

	row := client.Trace.Create().SetProjectID(project.ID).SetTraceID("t").SetKind(trace.KindUser).SaveX(ctx)
	req := client.Request.Create().SetProjectID(project.ID).SetTraceID(row.ID).SetModelID("m").
		SetRequestBody(objects.JSONRawMessage(`{}`)).SetStatus(request.StatusCompleted).SaveX(ctx)
	client.UsageLog.Create().SetRequestID(req.ID).SetProjectID(project.ID).SetModelID("m").SetPromptTokens(10).SetTotalTokens(10).SaveX(ctx)

	ask := riAIRequest{Anchor: objects.GUID{Type: ent.TypeTrace, ID: row.ID}}

	var snapshot riAISnapshot

	info, err := svc.aiScopeInfo(ctx, ask, &snapshot)
	require.NoError(t, err)
	require.NotNil(t, info)
	require.Equal(t, owner.ID, info.Company)

	// A window that selects nothing still belongs to the department's company.
	past := time.Now().Add(-48 * time.Hour)
	until := past.Add(time.Hour)
	ask.Since, ask.Until = &past, &until

	info, err = svc.aiScopeInfo(ctx, ask, &snapshot)
	require.NoError(t, err)
	require.Zero(t, info.Count)
	require.Equal(t, owner.ID, info.Company)
}

func TestRIAIPruneAllCompanies(t *testing.T) {
	index := newRIAITestIndex(t)
	rec := &riAIRecord{V: riAIRecordVersion, FP: "fp", Items: json.RawMessage(`[]`)}
	stale, fresh := strings.Repeat("a", 32)+".adv", strings.Repeat("b", 32)+".adv"
	old := time.Now().Add(-riAIAdviceRetention - time.Hour)

	for _, company := range []string{"c1", "c2"} {
		id := int(company[1] - '0')
		for _, name := range []string{stale, fresh} {
			require.True(t, index.saveAdvice(id, riAIKindRound, name, rec))
		}

		require.NoError(t, os.Chtimes(filepath.Join(index.root, "advice", company, riAIKindRound, stale), old, old))
	}

	index.prune()

	for _, company := range []string{"c1", "c2"} {
		require.NoFileExists(t, filepath.Join(index.root, "advice", company, riAIKindRound, stale))
		require.FileExists(t, filepath.Join(index.root, "advice", company, riAIKindRound, fresh))
	}

	require.False(t, index.saveAdvice(0, riAIKindRound, fresh, rec), "advice always belongs to a company")
}
