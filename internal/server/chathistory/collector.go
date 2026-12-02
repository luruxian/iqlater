// 职责: 在一次请求内累积履历数据，请求结束时组装 Event 交给 Sink。
// 关联文件:
//
//	internal/server/chathistory/event.go
//	internal/server/chathistory/accumulate.go
//	internal/ent/usagelog.go
//
// 注意事项:
//
//	所有导出方法 nil 接收者安全并 recover，采集出错不能影响请求；日志里不能出现消息内容。
//	Finish 只生效一次；Sink.Enqueue 在锁外调用。
package chathistory

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/llm"
)

// Sink 接收组装好的事件。
type Sink interface {
	Enqueue(ev *Event)
}

// Collector 在内存中累积一次请求的履历数据，并发安全。
type Collector struct {
	sink Sink

	mu     sync.Mutex
	ev     *Event
	acc    answerAccumulator
	direct *llm.Message // 非流式回答
	dFin   string
	usage  *llm.Usage

	finished bool // assemble 之后事件已交给 sink，所有写入都要忽略

	once sync.Once
}

// NewCollector 接管 ev；调用方此后不应再修改它。
func NewCollector(sink Sink, ev *Event) *Collector {
	if ev == nil {
		return nil
	}

	if ev.Version == 0 {
		ev.Version = EventVersion
	}

	if ev.LLMRequestID == uuid.Nil {
		ev.LLMRequestID = newID()
	}

	if ev.OutputMessageID == uuid.Nil {
		ev.OutputMessageID = newID()
	}

	if ev.StartedAt.IsZero() {
		ev.StartedAt = time.Now()
	}

	return &Collector{sink: sink, ev: ev}
}

func newID() uuid.UUID {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.New()
	}

	return id
}

func guard(op string) {
	if r := recover(); r != nil {
		log.Error(context.Background(), "chat history collector panic recovered",
			zap.String("op", op), zap.Any("panic", r))
	}
}

func (c *Collector) IDs() (llmRequestID, outputMessageID uuid.UUID) {
	if c == nil {
		return uuid.Nil, uuid.Nil
	}

	defer guard("ids")

	c.mu.Lock()
	defer c.mu.Unlock()

	return c.ev.LLMRequestID, c.ev.OutputMessageID
}

func (c *Collector) SetRequestID(id int) {
	if c == nil {
		return
	}

	defer guard("set_request_id")

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.finished {
		return
	}

	c.ev.RequestID = &id
}

func (c *Collector) SetRoute(channelID int, channelType, model string) {
	if c == nil {
		return
	}

	defer guard("set_route")

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.finished {
		return
	}

	c.ev.ChannelID = &channelID
	c.ev.ChannelType = channelType
	c.ev.SelectedModel = model
}

// ObserveResponse 记录非流式响应。
func (c *Collector) ObserveResponse(resp *llm.Response) {
	if c == nil || resp == nil {
		return
	}

	defer guard("observe_response")

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.finished {
		return
	}

	if resp.Usage != nil {
		c.usage = resp.Usage
	}

	for i := range resp.Choices {
		ch := &resp.Choices[i]
		if ch.Index != 0 {
			continue
		}

		if ch.FinishReason != nil {
			c.dFin = *ch.FinishReason
		}

		if ch.Message != nil {
			m := *ch.Message
			c.direct = &m
		}
	}
}

// ObserveStreamChunk 记录一个流式分片。
func (c *Collector) ObserveStreamChunk(resp *llm.Response) {
	if c == nil || resp == nil {
		return
	}

	defer guard("observe_stream_chunk")

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.finished {
		return
	}

	if resp.Usage != nil {
		c.usage = resp.Usage
	}

	if c.ev.FirstTokenMs == nil && len(resp.Choices) > 0 {
		ms := time.Since(c.ev.StartedAt).Milliseconds()
		c.ev.FirstTokenMs = &ms
	}

	c.acc.Add(resp)
}

func (c *Collector) SetUsageLog(ul *ent.UsageLog) {
	if c == nil || ul == nil {
		return
	}

	defer guard("set_usage_log")

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.finished {
		return
	}

	c.ev.ProviderCost = ul.TotalCost
	c.ev.PricingVersion = ul.CostPriceReferenceID
}

func (c *Collector) RecordAttempt(a Attempt) {
	if c == nil {
		return
	}

	defer guard("record_attempt")

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.finished {
		return
	}

	c.ev.Attempts = append(c.ev.Attempts, a)
}

// Finish 组装事件并入队；只有第一次调用生效。
func (c *Collector) Finish(status string, httpStatus int, err error) {
	if c == nil {
		return
	}

	defer guard("finish")

	c.once.Do(func() {
		ev := c.assemble(status, httpStatus, err)
		if c.sink != nil && ev != nil {
			c.sink.Enqueue(ev)
		}
	})
}

func (c *Collector) assemble(status string, httpStatus int, err error) *Event {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.finished = true

	ev := c.ev
	ev.Status = status
	ev.HTTPStatus = httpStatus
	ev.FinishedAt = time.Now()

	if c.usage != nil {
		ev.Usage = c.usage
	}

	out, fin := c.direct, c.dFin
	if out == nil {
		out, fin = c.acc.Message()
	}

	ev.Output, ev.FinishReason = out, fin

	if out == nil {
		ev.OutputMessageID = uuid.Nil
		ev.OutputStatus = ""
	} else {
		switch status {
		case "completed":
			ev.OutputStatus = OutputCompleted
		case "canceled", "failed":
			ev.OutputStatus = OutputIncomplete
		default:
			ev.OutputStatus = OutputCompleted
		}
	}

	if i := strings.Index(ev.SelectedModel, "/"); i > 0 {
		ev.SelectedProvider = ev.SelectedModel[:i]
	} else {
		ev.SelectedProvider = ev.ChannelType
	}

	if err != nil && ev.Error == nil {
		ee := &EventError{Stage: StageUpstream, Message: err.Error()}
		if len(ev.Attempts) == 0 {
			ee.Stage = StagePreUpstream
		}

		var re *llm.ResponseError
		if errors.As(err, &re) && re != nil {
			if re.StatusCode != 0 && ev.HTTPStatus == 0 {
				ev.HTTPStatus = re.StatusCode
			}

			switch {
			case re.Detail.Code != "":
				ee.Code = re.Detail.Code
			case re.StatusCode != 0:
				ee.Code = strconv.Itoa(re.StatusCode)
			}

			ee.Type = re.Detail.Type
			if re.Detail.Message != "" {
				ee.Message = re.Detail.Message
			}
		}

		ev.Error = ee
	}

	return ev
}
