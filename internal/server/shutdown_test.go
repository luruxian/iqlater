// 职责: 验证 HTTP 与 pprof 服务停止时给后续 OnStop 钩子留出时间：卡住的请求不能耗尽 fx 共享的停止超时。
// 关联文件:
//   internal/server/shutdown.go
//   internal/server/pprof.go
//   internal/server/server.go
//   internal/server/dependencies/fx_module.go

package server

import (
	"context"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"
)

func TestReserveShutdownBudget(t *testing.T) {
	base := time.Now()

	cases := []struct {
		name      string
		remaining time.Duration
		want      time.Duration
	}{
		{"keeps the reserve", 30 * time.Second, 20 * time.Second},
		{"floor when the reserve does not fit", 12 * time.Second, 3 * time.Second},
		{"never past the parent deadline", 2 * time.Second, 2 * time.Second},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			parent, cancel := context.WithDeadline(context.Background(), base.Add(c.remaining))
			defer cancel()

			ctx, done := reserveShutdownBudget(parent, base, 10*time.Second, 3*time.Second)
			defer done()

			dl, ok := ctx.Deadline()
			require.True(t, ok)
			require.Equal(t, base.Add(c.want), dl)
		})
	}

	t.Run("no deadline", func(t *testing.T) {
		ctx, done := reserveShutdownBudget(context.Background(), base, 10*time.Second, 3*time.Second)
		defer done()

		_, ok := ctx.Deadline()
		require.False(t, ok)
	})
}

// A request that never finishes must not hold Server.Shutdown until the shared fx stop deadline: hooks that stop
// after the HTTP server (chat history Stop, the database close) still run.
func TestShutdownLeavesBudgetForLaterHooks(t *testing.T) {
	oldReserve, oldFloor := shutdownReserve, shutdownFloor
	shutdownReserve, shutdownFloor = time.Second, 200*time.Millisecond
	t.Cleanup(func() { shutdownReserve, shutdownFloor = oldReserve, oldFloor })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())

	srv := New(Config{Host: "127.0.0.1", Port: port})

	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	entered := make(chan struct{})
	srv.GET("/block", func(c *gin.Context) {
		close(entered)
		<-release // like a non-streaming upstream call that ignores the request context
	})

	var laterHookRan atomic.Bool

	app := fxtest.New(t, fx.Invoke(func(lc fx.Lifecycle) {
		// Appended first, so it stops after the server hook (like chathistory.Module).
		lc.Append(fx.Hook{OnStop: func(context.Context) error {
			laterHookRan.Store(true)
			return nil
		}})
		lc.Append(fx.Hook{
			OnStart: func(context.Context) error {
				go func() { _ = srv.Run() }()
				return nil
			},
			OnStop: srv.Shutdown,
		})
	}))
	app.RequireStart()

	require.Eventually(t, func() bool {
		conn, err := net.Dial("tcp", listenAddr("127.0.0.1", port))
		if err == nil {
			_ = conn.Close()
		}

		return err == nil
	}, 2*time.Second, 10*time.Millisecond)

	go func() {
		resp, err := http.Get("http://" + listenAddr("127.0.0.1", port) + "/block")
		if err == nil {
			_ = resp.Body.Close()
		}
	}()
	<-entered

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_ = app.Stop(ctx)
	require.True(t, laterHookRan.Load(), "the hook after the HTTP server must run")
}

// A streaming CPU profile must not hold the pprof shutdown until the shared fx stop deadline.
func TestPprofShutdownLeavesBudgetForLaterHooks(t *testing.T) {
	oldReserve, oldFloor := shutdownReserve, shutdownFloor
	shutdownReserve, shutdownFloor = time.Second, 200*time.Millisecond
	t.Cleanup(func() { shutdownReserve, shutdownFloor = oldReserve, oldFloor })

	p := &pprofServer{}
	require.NoError(t, p.start(Pprof{Enabled: true, Addr: "127.0.0.1:0"}))

	started := make(chan struct{})

	go func() {
		resp, err := http.Get("http://" + p.addr + "/debug/pprof/profile?seconds=30")
		close(started)

		if err == nil {
			_ = resp.Body.Close()
		}
	}()

	// The profile handler holds the connection open; give the request time to reach it.
	time.Sleep(200 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	require.NoError(t, p.shutdown(ctx))
	require.NoError(t, ctx.Err(), "pprof shutdown must return before the shared stop deadline")

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the streaming profile connection was not closed")
	}
}
