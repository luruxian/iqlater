// 职责: 计算 HTTP 与 pprof 服务停止可用的时间，给 fx 中排在它之后的 OnStop 钩子留出预算。
// 关联文件:
//   internal/server/server.go
//   internal/server/pprof.go
//   internal/server/chathistory/fx_module.go
//   internal/server/dependencies/fx_module.go
// 注意事项:
//   fx 所有 OnStop 共用一个停止超时的 ctx，ctx 到期后剩下的钩子直接跳过（不报错、不执行）。
//   HTTP 服务最先停止，且会等活动连接结束；不留预算的话，一个不看请求 ctx 的上游调用就能让聊天履历 Stop
//   （内存事件转溢出文件）和数据库关闭都被跳过，事件无声丢失。

package server

import (
	"context"
	"time"
)

var (
	// shutdownReserve is kept for the hooks that stop after the HTTP server.
	shutdownReserve = 10 * time.Second
	// shutdownFloor is the least time the HTTP server gets when the reserve does not fit.
	shutdownFloor = 3 * time.Second
)

// reserveShutdownBudget returns a ctx whose deadline is parent's minus reserve, but at least floor from now and
// never past parent's deadline. Without a parent deadline it only adds a cancel.
func reserveShutdownBudget(parent context.Context, now time.Time, reserve, floor time.Duration) (context.Context, context.CancelFunc) {
	dl, ok := parent.Deadline()
	if !ok {
		return context.WithCancel(parent)
	}

	budget := dl.Sub(now) - reserve
	if budget < floor {
		budget = floor
	}

	return context.WithDeadline(parent, now.Add(budget))
}
