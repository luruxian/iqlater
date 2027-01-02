// 职责: 验证清理任务在并发保留、会话仍在使用和外部存储删除失败时不丢数据、不留孤儿对象。
// 关联文件:
//   internal/server/gc/gc.go
// 遵循的 Rules:
//   .agents/rules/go-general.md

package gc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/ent/requestexecution"
	"github.com/looplj/axonhub/internal/ent/thread"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/server/biz"
)

// beforeFirstDelete runs fn after the cleanup selected its batch and before it deletes it.
func beforeFirstDelete(fn func(context.Context) error) ent.Hook {
	done := false

	return func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			if m.Op().Is(ent.OpDelete) && !done {
				done = true
				if err := fn(ctx); err != nil {
					return nil, err
				}
			}

			return next.Mutate(ctx, m)
		})
	}
}

func TestCleanupUsageLogs_KeepsLogsRetainedAfterSelection(t *testing.T) {
	worker, ctx, client, proj := setupBodyCleanupWorker(t)
	oldAt := time.Now().AddDate(0, 0, -10)
	tr := client.Trace.Create().SetProjectID(proj.ID).SetTraceID("late-retained").SaveX(ctx)
	req := client.Request.Create().SetProjectID(proj.ID).SetTraceID(tr.ID).SetModelID("m").
		SetStatus(request.StatusCompleted).SetRequestBody(objects.JSONRawMessage(`{}`)).SaveX(ctx)
	usage := client.UsageLog.Create().SetProjectID(proj.ID).SetRequestID(req.ID).SetModelID("m").SetCreatedAt(oldAt).SaveX(ctx)
	client.UsageLog.Use(beforeFirstDelete(func(ctx context.Context) error {
		return client.Trace.UpdateOneID(tr.ID).SetStatus(trace.StatusRetained).Exec(ctx)
	}))

	require.NoError(t, worker.cleanupUsageLogs(ctx, 7, false))
	_, err := client.UsageLog.Get(ctx, usage.ID)
	require.NoError(t, err)
}

func TestCleanupThreads_KeepsThreadRetainedAfterSelection(t *testing.T) {
	worker, ctx, client, proj := setupBodyCleanupWorker(t)
	th := client.Thread.Create().SetProjectID(proj.ID).SetThreadID("late-retained").SetCreatedAt(time.Now().AddDate(0, 0, -10)).SaveX(ctx)
	client.Thread.Use(beforeFirstDelete(func(ctx context.Context) error {
		return client.Thread.UpdateOneID(th.ID).SetStatus(thread.StatusRetained).Exec(ctx)
	}))

	require.NoError(t, worker.cleanupThreads(ctx, 7, false))
	_, err := client.Thread.Get(ctx, th.ID)
	require.NoError(t, err)
}

func TestCleanupTraces_KeepsTraceRetainedAfterSelection(t *testing.T) {
	worker, ctx, client, proj := setupBodyCleanupWorker(t)
	tr := client.Trace.Create().SetProjectID(proj.ID).SetTraceID("late-retained").SetCreatedAt(time.Now().AddDate(0, 0, -10)).SaveX(ctx)
	client.Trace.Use(beforeFirstDelete(func(ctx context.Context) error {
		return client.Trace.UpdateOneID(tr.ID).SetStatus(trace.StatusRetained).Exec(ctx)
	}))

	require.NoError(t, worker.cleanupTraces(ctx, 7, false))
	_, err := client.Trace.Get(ctx, tr.ID)
	require.NoError(t, err)
}

func createExternalRequest(t *testing.T, ctx context.Context, client *ent.Client, projectID, storageID int) *ent.Request {
	t.Helper()

	return client.Request.Create().SetProjectID(projectID).SetDataStorageID(storageID).SetModelID("m").
		SetStatus(request.StatusCompleted).SetRequestBody(objects.JSONRawMessage(`{}`)).
		SetCreatedAt(time.Now().AddDate(0, 0, -10)).SaveX(ctx)
}

// blockKey makes deleting key fail by putting a non-empty directory in its place.
func blockKey(t *testing.T, baseDir, key string) {
	t.Helper()
	createDirForKey(t, baseDir, key)
	require.NoError(t, os.WriteFile(filepath.Join(pathForKey(baseDir, key), "child"), []byte("x"), 0o644))
}

func TestCleanupRequests_KeepsRequestUntilExternalDeleteSucceeds(t *testing.T) {
	worker, ctx, storage, baseDir := setupWorkerWithFSStorage(t)
	client := worker.Ent
	proj := client.Project.Create().SetName("p").SetStatus(project.StatusActive).SaveX(ctx)
	blocked := createExternalRequest(t, ctx, client, proj.ID, storage.ID)
	removable := createExternalRequest(t, ctx, client, proj.ID, storage.ID)
	blockedKey := biz.GenerateRequestBodyKey(proj.ID, blocked.ID)
	blockKey(t, baseDir, blockedKey)

	require.Error(t, worker.cleanupRequests(ctx, 7, false))
	require.Equal(t, []int{blocked.ID}, client.Request.Query().IDsX(ctx), "only request %d may go", removable.ID)

	require.NoError(t, os.RemoveAll(pathForKey(baseDir, blockedKey)))
	require.NoError(t, worker.cleanupRequests(ctx, 7, false))
	require.Zero(t, client.Request.Query().CountX(ctx))
}

func TestCleanupRequests_KeepsExecutionUntilExternalDeleteSucceeds(t *testing.T) {
	worker, ctx, storage, baseDir := setupWorkerWithFSStorage(t)
	client := worker.Ent
	proj := client.Project.Create().SetName("p").SetStatus(project.StatusActive).SaveX(ctx)
	req := createExternalRequest(t, ctx, client, proj.ID, storage.ID)
	exec := client.RequestExecution.Create().SetProjectID(proj.ID).SetRequestID(req.ID).SetDataStorageID(storage.ID).
		SetModelID("m").SetStatus(requestexecution.StatusCompleted).SetRequestBody(objects.JSONRawMessage(`{}`)).
		SetCreatedAt(time.Now().AddDate(0, 0, -10)).SaveX(ctx)
	key := biz.GenerateExecutionRequestBodyKey(proj.ID, req.ID, exec.ID)
	blockKey(t, baseDir, key)

	require.Error(t, worker.cleanupRequests(ctx, 7, false))
	require.Equal(t, []int{exec.ID}, client.RequestExecution.Query().IDsX(ctx))

	require.NoError(t, os.RemoveAll(pathForKey(baseDir, key)))
	require.NoError(t, worker.cleanupRequests(ctx, 7, false))
	require.Zero(t, client.RequestExecution.Query().CountX(ctx))
}

// Other files, such as generated audio, may share the request directory and must not pin the row forever.
func TestCleanupRequests_NonEmptyDirectoryDoesNotKeepRequest(t *testing.T) {
	worker, ctx, storage, baseDir := setupWorkerWithFSStorage(t)
	client := worker.Ent
	proj := client.Project.Create().SetName("p").SetStatus(project.StatusActive).SaveX(ctx)
	req := createExternalRequest(t, ctx, client, proj.ID, storage.ID)
	blockKey(t, baseDir, biz.GenerateRequestDirKey(proj.ID, req.ID))

	require.NoError(t, worker.cleanupRequests(ctx, 7, false))
	require.Zero(t, client.Request.Query().CountX(ctx))
}

// A storage that no longer exists can never be cleaned, so its rows must not be kept forever.
func TestCleanupRequests_MissingStorageDoesNotKeepRequest(t *testing.T) {
	worker, ctx, _, _ := setupWorkerWithFSStorage(t)
	client := worker.Ent
	proj := client.Project.Create().SetName("p").SetStatus(project.StatusActive).SaveX(ctx)
	createExternalRequest(t, ctx, client, proj.ID, 999999)

	require.NoError(t, worker.cleanupRequests(ctx, 7, false))
	require.Zero(t, client.Request.Query().CountX(ctx))
}

func createTraceRequest(t *testing.T, ctx context.Context, client *ent.Client, projectID, traceID int, createdAt time.Time) *ent.Request {
	t.Helper()

	return client.Request.Create().SetProjectID(projectID).SetTraceID(traceID).SetModelID("m").
		SetStatus(request.StatusCompleted).SetRequestBody(objects.JSONRawMessage(`{}`)).
		SetCreatedAt(createdAt).SaveX(ctx)
}

func TestCleanupTraces_KeepsOldTraceWithRecentRequest(t *testing.T) {
	worker, ctx, client, proj := setupBodyCleanupWorker(t)
	oldAt := time.Now().AddDate(0, 0, -10)
	active := client.Trace.Create().SetProjectID(proj.ID).SetTraceID("active").SetCreatedAt(oldAt).SaveX(ctx)
	client.Trace.Create().SetProjectID(proj.ID).SetTraceID("empty").SetCreatedAt(oldAt).SaveX(ctx)
	createTraceRequest(t, ctx, client, proj.ID, active.ID, time.Now())

	require.NoError(t, worker.cleanupTraces(ctx, 7, false))
	require.Equal(t, []int{active.ID}, client.Trace.Query().IDsX(ctx))
}

func TestCleanupTraces_KeepsTraceUsedAfterSelection(t *testing.T) {
	worker, ctx, client, proj := setupBodyCleanupWorker(t)
	tr := client.Trace.Create().SetProjectID(proj.ID).SetTraceID("resumed").SetCreatedAt(time.Now().AddDate(0, 0, -10)).SaveX(ctx)
	client.Trace.Use(beforeFirstDelete(func(ctx context.Context) error {
		createTraceRequest(t, ctx, client, proj.ID, tr.ID, time.Now())
		return nil
	}))

	require.NoError(t, worker.cleanupTraces(ctx, 7, false))
	require.Equal(t, []int{tr.ID}, client.Trace.Query().IDsX(ctx))
}

func TestCleanupThreads_KeepsOldThreadWithTrace(t *testing.T) {
	worker, ctx, client, proj := setupBodyCleanupWorker(t)
	oldAt := time.Now().AddDate(0, 0, -10)
	active := client.Thread.Create().SetProjectID(proj.ID).SetThreadID("active").SetCreatedAt(oldAt).SaveX(ctx)
	client.Thread.Create().SetProjectID(proj.ID).SetThreadID("empty").SetCreatedAt(oldAt).SaveX(ctx)
	client.Trace.Create().SetProjectID(proj.ID).SetThreadID(active.ID).SetTraceID("recent").SaveX(ctx)

	require.NoError(t, worker.cleanupThreads(ctx, 7, false))
	require.Equal(t, []int{active.ID}, client.Thread.Query().IDsX(ctx))
}

func TestCleanupThreads_KeepsThreadUsedAfterSelection(t *testing.T) {
	worker, ctx, client, proj := setupBodyCleanupWorker(t)
	th := client.Thread.Create().SetProjectID(proj.ID).SetThreadID("resumed").SetCreatedAt(time.Now().AddDate(0, 0, -10)).SaveX(ctx)
	client.Thread.Use(beforeFirstDelete(func(ctx context.Context) error {
		return client.Trace.Create().SetProjectID(proj.ID).SetThreadID(th.ID).SetTraceID("recent").Exec(ctx)
	}))

	require.NoError(t, worker.cleanupThreads(ctx, 7, false))
	require.Equal(t, []int{th.ID}, client.Thread.Query().IDsX(ctx))
}

// An expired session must disappear in a single run, which depends on deleting children first.
func TestRunCleanup_RemovesExpiredSessionInOneRun(t *testing.T) {
	worker, ctx, client, proj := setupBodyCleanupWorker(t)
	oldAt := time.Now().AddDate(0, 0, -10)
	th := client.Thread.Create().SetProjectID(proj.ID).SetThreadID("expired").SetCreatedAt(oldAt).SaveX(ctx)
	tr := client.Trace.Create().SetProjectID(proj.ID).SetThreadID(th.ID).SetTraceID("expired").SetCreatedAt(oldAt).SaveX(ctx)
	req := createTraceRequest(t, ctx, client, proj.ID, tr.ID, oldAt)
	createBodyTestExecution(t, ctx, client, req, oldAt, objects.JSONRawMessage(`{}`), nil)

	worker.runCleanup(ctx, true, map[string]int{biz.CleanupResourceRequests: 7})
	require.Zero(t, client.RequestExecution.Query().CountX(ctx))
	require.Zero(t, client.Request.Query().CountX(ctx))
	require.Zero(t, client.Trace.Query().CountX(ctx))
	require.Zero(t, client.Thread.Query().CountX(ctx))
}

func TestCleanupRequests_KeepsRequestAndFilesWhileExecutionRemains(t *testing.T) {
	worker, ctx, storage, baseDir := setupWorkerWithFSStorage(t)
	client := worker.Ent
	proj := client.Project.Create().SetName("p").SetStatus(project.StatusActive).SaveX(ctx)
	req := createExternalRequest(t, ctx, client, proj.ID, storage.ID)
	exec := createBodyTestExecution(t, ctx, client, req, time.Now(), objects.JSONRawMessage(`{}`), nil)
	key := biz.GenerateRequestBodyKey(proj.ID, req.ID)
	createFileForKey(t, baseDir, key)

	require.NoError(t, worker.cleanupRequests(ctx, 7, false))
	require.Equal(t, []int{req.ID}, client.Request.Query().IDsX(ctx))
	require.FileExists(t, pathForKey(baseDir, key))

	client.RequestExecution.DeleteOneID(exec.ID).ExecX(ctx)
	require.NoError(t, worker.cleanupRequests(ctx, 7, false))
	require.Zero(t, client.Request.Query().CountX(ctx))
	require.NoFileExists(t, pathForKey(baseDir, key))
}
