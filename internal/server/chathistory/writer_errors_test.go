// 职责: 验证写入错误的分类（临时 / 单个事件 / 未知）和指标 application 标签的取值与基数上限。
// 关联文件:
//   internal/server/chathistory/writer_errors.go
//   internal/server/chathistory/metrics.go

package chathistory

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/privacy"
	"github.com/looplj/axonhub/internal/ent/schema/schematype"
	"github.com/looplj/axonhub/llm"
)

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func TestClassifyError(t *testing.T) {
	pg := func(code string) error { return fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: code}) }

	cases := []struct {
		name string
		err  error
		want errClass
	}{
		{"connection 08006", pg("08006"), errTransient},
		{"connection 08000", pg("08000"), errTransient},
		{"serialization", pg("40001"), errTransient},
		{"deadlock", pg("40P01"), errTransient},
		{"admin shutdown", pg("57P01"), errTransient},
		{"too many connections", pg("53300"), errTransient},
		{"disk full", pg("53100"), errTransient},
		{"out of memory", pg("53200"), errTransient},
		{"crash shutdown", pg("57P02"), errTransient},
		{"cannot connect now", pg("57P03"), errTransient},
		{"lock not available", pg("55P03"), errTransient},
		{"connection does not exist", pg("08003"), errTransient},
		{"net error", fmt.Errorf("x: %w", timeoutErr{}), errTransient},
		{"deadline", fmt.Errorf("x: %w", context.DeadlineExceeded), errTransient},
		{"bad conn", fmt.Errorf("x: %w", driver.ErrBadConn), errTransient},
		{"unique violation", pg("23505"), errEvent},
		{"not null", pg("23502"), errEvent},
		{"data exception", pg("22001"), errEvent},
		{"privacy deny", fmt.Errorf("x: %w", privacy.Deny), errEvent},
		{"cross company", fmt.Errorf("x: %w", schematype.ErrCrossCompanyWrite), errEvent},
		{"invalid event", fmt.Errorf("x: %w", errInvalidEvent), errEvent},
		{"validation", &ent.ValidationError{Name: "role"}, errEvent},
		{"panic", &panicError{value: "boom"}, errEvent},
		{"undefined table", pg("42P01"), errUnknown},
		{"plain", errors.New("something odd"), errUnknown},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, classifyError(c.err))
		})
	}
}

func TestValidateEvent(t *testing.T) {
	ok := &Event{LLMRequestID: uuid.New(), CompanyID: 1, ProjectID: 1, UserID: 1}
	require.NoError(t, validateEvent(ok))

	noOutputID := *ok
	noOutputID.Output = &llm.Message{Role: "assistant"}
	require.ErrorIs(t, validateEvent(&noOutputID), errInvalidEvent)

	withOutputID := noOutputID
	withOutputID.OutputMessageID = uuid.New()
	require.NoError(t, validateEvent(&withOutputID))
}

func TestApplicationLabel(t *testing.T) {
	m, err := NewMetrics(nil)
	require.NoError(t, err)

	require.Equal(t, "IQLater", m.applicationLabel(&Event{Application: "IQLater", UserAgent: "x/1"}))
	require.Equal(t, "claude-cli", m.applicationLabel(&Event{UserAgent: "claude-cli/1.2.3 (external, cli)"}))
	require.Equal(t, "curl", m.applicationLabel(&Event{UserAgent: "curl"}))
	require.Equal(t, "Mozilla", m.applicationLabel(&Event{UserAgent: "Mozilla 5.0"}))
	require.Equal(t, "unknown", m.applicationLabel(&Event{}))
	require.Equal(t, "unknown", m.applicationLabel(&Event{UserAgent: "/1.0"}))
}

func TestApplicationLabelCap(t *testing.T) {
	m, err := NewMetrics(nil)
	require.NoError(t, err)

	// "IQLater", "claude-cli", ... above are not in this instance; fill exactly 50 distinct values concurrently.
	var wg sync.WaitGroup

	for i := range maxApplicationLabels {
		wg.Add(1)

		go func() {
			defer wg.Done()
			require.Equal(t, "app-"+strconv.Itoa(i), m.applicationLabel(&Event{Application: "app-" + strconv.Itoa(i)}))
		}()
	}

	wg.Wait()

	require.Equal(t, "other", m.applicationLabel(&Event{Application: "app-50"}))
	require.Equal(t, "app-7", m.applicationLabel(&Event{Application: "app-7"}))
}
