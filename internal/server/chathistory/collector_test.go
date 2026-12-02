// 职责: 验证请求内采集器：只结束一次、失败阶段与错误码、流取消保留部分回答、并发与 panic 隔离、事件大小和分片键。
// 关联文件:
//   internal/server/chathistory/collector.go
//   internal/server/chathistory/event.go
//   internal/server/chathistory/accumulate.go

package chathistory

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/llm"
)

type memSink struct {
	mu  sync.Mutex
	evs []*Event
}

func (s *memSink) Enqueue(ev *Event) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.evs = append(s.evs, ev)
}

type panicSink struct{}

func (panicSink) Enqueue(*Event) { panic("boom") }

func newTestCollector(s Sink) *Collector {
	return NewCollector(s, &Event{CompanyID: 1, ProjectID: 2, UserID: 3, RequestedModel: "m"})
}

func textChunk(s string) *llm.Response {
	return delta(llm.Message{Role: "assistant", Content: llm.MessageContent{Content: &s}}, "")
}

func TestCollectorFinishOnce(t *testing.T) {
	s := &memSink{}
	c := newTestCollector(s)
	c.Finish("completed", 200, nil)
	c.Finish("failed", 500, errors.New("x"))
	require.Len(t, s.evs, 1)
	require.Equal(t, "completed", s.evs[0].Status)
	require.Equal(t, 1, s.evs[0].Version)
}

func TestCollectorPreUpstreamFailure(t *testing.T) {
	s := &memSink{}
	c := newTestCollector(s)
	c.Finish("failed", 0, &llm.ResponseError{StatusCode: 403, Detail: llm.ErrorDetail{Type: "permission_error", Message: "no access"}})

	ev := s.evs[0]
	require.Equal(t, "failed", ev.Status)
	require.Equal(t, 403, ev.HTTPStatus)
	require.Nil(t, ev.Output)
	require.Nil(t, ev.RequestID)
	require.Equal(t, uuid.Nil, ev.OutputMessageID)
	require.Empty(t, ev.Attempts)
	require.NotNil(t, ev.Error)
	require.Equal(t, "pre_upstream", ev.Error.Stage)
	require.Equal(t, "403", ev.Error.Code) // Detail.Code 为空，回落到状态码
	require.Equal(t, "permission_error", ev.Error.Type)
	require.Equal(t, "no access", ev.Error.Message)
}

func TestCollectorUpstreamFailureStage(t *testing.T) {
	s := &memSink{}
	c := newTestCollector(s)
	c.RecordAttempt(Attempt{Number: 1, Status: "failed"})
	c.Finish("failed", 502, errors.New("bad gateway"))
	require.Equal(t, "upstream", s.evs[0].Error.Stage)
	require.Len(t, s.evs[0].Attempts, 1)
}

func TestCollectorStreamCanceledKeepsPartialAnswer(t *testing.T) {
	s := &memSink{}
	c := newTestCollector(s)
	c.ObserveStreamChunk(textChunk("foo"))
	c.ObserveStreamChunk(textChunk("bar"))
	c.Finish("canceled", 499, context.Canceled)

	ev := s.evs[0]
	require.Equal(t, "incomplete", ev.OutputStatus)
	require.Equal(t, "foobar", *ev.Output.Content.Content)
	require.NotNil(t, ev.FirstTokenMs)
}

func TestCollectorNonStreamAndUsageLog(t *testing.T) {
	s := &memSink{}
	c := newTestCollector(s)
	c.SetRequestID(7)

	msg := llm.Message{Role: "assistant", Content: llm.MessageContent{Content: sp("hi")}}
	fin := "stop"
	c.ObserveResponse(&llm.Response{
		Choices: []llm.Choice{{Message: &msg, FinishReason: &fin}},
		Usage:   &llm.Usage{PromptTokens: 3},
	})

	cost := 1.5
	c.SetUsageLog(&ent.UsageLog{TotalCost: &cost, CostPriceReferenceID: "v1"})
	c.Finish("completed", 200, nil)

	ev := s.evs[0]
	require.Equal(t, 7, *ev.RequestID)
	require.Equal(t, "completed", ev.OutputStatus)
	require.Equal(t, "stop", ev.FinishReason)
	require.Equal(t, "hi", *ev.Output.Content.Content)
	require.Equal(t, int64(3), ev.Usage.PromptTokens)
	require.Equal(t, 1.5, *ev.ProviderCost)
	require.Equal(t, "v1", ev.PricingVersion)
}

func TestCollectorSelectedProvider(t *testing.T) {
	s := &memSink{}
	c := newTestCollector(s)
	c.SetRoute(1, "openai", "sub2api-openai/gpt-x")
	c.Finish("completed", 200, nil)
	require.Equal(t, "sub2api-openai", s.evs[0].SelectedProvider)

	s2 := &memSink{}
	c2 := newTestCollector(s2)
	c2.SetRoute(1, "openai", "gpt-x")
	c2.Finish("completed", 200, nil)
	require.Equal(t, "openai", s2.evs[0].SelectedProvider)
}

func TestCollectorNilSafe(t *testing.T) {
	var c *Collector

	require.NotPanics(t, func() {
		a, b := c.IDs()
		require.Equal(t, uuid.Nil, a)
		require.Equal(t, uuid.Nil, b)
		c.SetRequestID(1)
		c.SetRoute(1, "a", "b")
		c.ObserveResponse(&llm.Response{})
		c.ObserveStreamChunk(&llm.Response{})
		c.SetUsageLog(&ent.UsageLog{})
		c.RecordAttempt(Attempt{})
		c.Finish("failed", 0, nil)
	})
}

func TestCollectorRecoversSinkPanic(t *testing.T) {
	c := newTestCollector(panicSink{})
	require.NotPanics(t, func() { c.Finish("completed", 200, nil) })
}

func TestCollectorConcurrent(t *testing.T) {
	s := &memSink{}
	c := newTestCollector(s)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()
			c.ObserveStreamChunk(textChunk("x"))
			c.RecordAttempt(Attempt{})
			c.Finish("completed", 200, nil)
		}()
	}

	wg.Wait()
	require.Len(t, s.evs, 1)
}

func TestEventApproxBytes(t *testing.T) {
	img := "data:image/png;base64," + strings.Repeat("A", 1<<20)
	ev := &Event{Messages: []llm.Message{{Role: "user", Content: llm.MessageContent{
		MultipleContent: []llm.MessageContentPart{{Type: "image_url", ImageURL: &llm.ImageURL{URL: img}}},
	}}}}
	require.GreaterOrEqual(t, ev.ApproxBytes(), int64(1<<20))
}

func TestEventShardKeyStable(t *testing.T) {
	a := &Event{ProjectID: 1, UserID: 2}
	b := &Event{ProjectID: 1, UserID: 2}
	require.Equal(t, a.ShardKey(), b.ShardKey())
	require.NotEqual(t, a.ShardKey(), (&Event{ProjectID: 2, UserID: 1}).ShardKey())
}

func TestCollectorErrorCodePrefersDetailCode(t *testing.T) {
	s := &memSink{}
	c := newTestCollector(s)
	c.Finish("failed", 0, &llm.ResponseError{StatusCode: 429, Detail: llm.ErrorDetail{Code: "quota_exceeded", Type: "t"}})
	require.Equal(t, "quota_exceeded", s.evs[0].Error.Code)
	require.Equal(t, 429, s.evs[0].HTTPStatus)
}

func TestCollectorSetRequestID(t *testing.T) {
	s := &memSink{}
	c := newTestCollector(s)
	c.SetRequestID(9)
	c.Finish("failed", 500, errors.New("x"))
	require.Equal(t, 9, *s.evs[0].RequestID)
}

// readingSink 在另一个 goroutine 里读取事件，同时调用方继续调用 mutator；-race 下回归会报数据竞争。
type readingSink struct{ done chan struct{} }

func (s *readingSink) Enqueue(ev *Event) {
	go func() {
		defer close(s.done)

		for i := 0; i < 2000; i++ {
			_ = len(ev.Attempts)
			_ = ev.RequestID
			_ = ev.ChannelID
			_ = ev.ProviderCost
			_ = ev.SelectedModel
			_ = ev.Output
			_ = ev.FirstTokenMs
		}
	}()
}

func TestCollectorIgnoresMutationsAfterFinish(t *testing.T) {
	s := &readingSink{done: make(chan struct{})}
	c := newTestCollector(s)
	c.Finish("completed", 200, nil)

	cost := 1.0
	for i := 0; i < 2000; i++ {
		c.RecordAttempt(Attempt{Number: i})
		c.SetRequestID(i)
		c.SetRoute(i, "t", "m")
		c.SetUsageLog(&ent.UsageLog{TotalCost: &cost})
		c.ObserveStreamChunk(textChunk("x"))
		c.ObserveResponse(&llm.Response{})
	}

	<-s.done
	require.Empty(t, c.ev.Attempts)
	require.Nil(t, c.ev.RequestID)
}
