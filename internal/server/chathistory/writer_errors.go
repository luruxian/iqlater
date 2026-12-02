// 职责: 把写入履历时遇到的错误分成临时错误、单个事件的错误和未知错误（spec 6.2"失败分两类处理"）。
// 关联文件:
//   internal/server/chathistory/writer.go
//   internal/ent/schema/schematype/company_scope.go
// 注意事项:
//   未知错误按临时错误重试；只有未知错误重试 3 次都落在同一个事件上时，才把该事件当作单个事件的错误送进死信。
//   明确的临时错误（连接、超时、死锁）不是事件本身的问题，不送死信，重试耗尽后返回 error 由调用方溢出整批。

package chathistory

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/privacy"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
)

type errClass int

const (
	// errUnknown is retried like a transient error.
	errUnknown errClass = iota
	// errTransient rolls back and retries the whole batch.
	errTransient
	// errEvent rolls back to the event's savepoint and dead-letters the event.
	errEvent
)

func (c errClass) String() string {
	switch c {
	case errTransient:
		return "transient"
	case errEvent:
		return "event"
	default:
		return "unknown"
	}
}

// errInvalidEvent marks an event that fails validation (missing identity, unknown department or user, bad data).
var errInvalidEvent = errors.New("invalid chat history event")

// panicError is a panic recovered while writing one event.
type panicError struct {
	value any
}

func (e *panicError) Error() string {
	return fmt.Sprintf("panic while writing chat history event: %v", e.value)
}

// classifyError decides how the writer handles err.
func classifyError(err error) errClass {
	if err == nil {
		return errUnknown
	}

	var pe *panicError

	var ve *ent.ValidationError

	if errors.As(err, &pe) || errors.As(err, &ve) ||
		errors.Is(err, errInvalidEvent) ||
		errors.Is(err, schematype.ErrCrossCompanyWrite) ||
		errors.Is(err, privacy.Deny) {
		return errEvent
	}

	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch {
		// 08 connection, 53 insufficient resources, 57P01-03 shutdown / cannot connect now, 55P03 lock not
		// available, 40001 / 40P01 serialization failure and deadlock: the database, not the event, is the problem.
		case strings.HasPrefix(pg.Code, "08"), strings.HasPrefix(pg.Code, "53"),
			pg.Code == "57P01", pg.Code == "57P02", pg.Code == "57P03", pg.Code == "55P03",
			pg.Code == "40001", pg.Code == "40P01":
			return errTransient
		case strings.HasPrefix(pg.Code, "23"), strings.HasPrefix(pg.Code, "22"):
			return errEvent
		default:
			return errUnknown
		}
	}

	var ne net.Error

	var ce *pgconn.ConnectError

	if errors.As(err, &ne) || errors.As(err, &ce) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, driver.ErrBadConn) ||
		pgconn.Timeout(err) {
		return errTransient
	}

	return errUnknown
}
