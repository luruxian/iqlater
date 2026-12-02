// 职责: 一次性验证工具，检查真实客户端在多轮请求里是否原样回传更早的非回答消息。
// 关联文件:
//
//	internal/server/chathistory/normalize.go
//	internal/server/biz/request_body_chunks.go
//	internal/server/api/openai.go
//	cmd/chathistory-probe/compare.go
//
// 注意事项:
//
//	数据库模式只执行 SELECT，不写任何数据；分块请求体通过 biz.LoadChunkedRequestBody 还原，需要 ent 客户端，因此用 ent 只读查询。
//	使用 previous_response_id 的 Responses 请求只携带增量输入，报告“history not present in body”，不参与比较。
//	只打印消息长度和前 80 个字符。
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/request"
	_ "github.com/looplj/axonhub/internal/ent/runtime"
	"github.com/looplj/axonhub/internal/ent/thread"
	"github.com/looplj/axonhub/internal/ent/trace"
	"github.com/looplj/axonhub/internal/server/biz"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
	"github.com/looplj/axonhub/llm/transformer"
	"github.com/looplj/axonhub/llm/transformer/anthropic"
	"github.com/looplj/axonhub/llm/transformer/gemini"
	"github.com/looplj/axonhub/llm/transformer/openai"
	"github.com/looplj/axonhub/llm/transformer/openai/responses"
)

// sample 是一轮请求转换后的结果。
type sample struct {
	Label      string
	Messages   []llm.Message
	NoHistory  bool // Responses 请求带 previous_response_id，body 里没有历史
	SkipReason string
}

// inboundFor 返回与 internal/server/api 里 handler 相同的入站 transformer 及探测用的请求路径。
func inboundFor(format string) (transformer.Inbound, string, bool) {
	switch format {
	case "openai_chat", string(llm.APIFormatOpenAIChatCompletion):
		return openai.NewInboundTransformer(), "/v1/chat/completions", true
	case "anthropic", string(llm.APIFormatAnthropicMessage):
		return anthropic.NewInboundTransformer(), "/anthropic/v1/messages", true
	case "openai_responses", string(llm.APIFormatOpenAIResponse):
		return responses.NewInboundTransformer(), "/v1/responses", true
	case "gemini", string(llm.APIFormatGeminiContents):
		// Gemini 的模型名来自 URL，探测用固定路径。
		return gemini.NewInboundTransformer(), "/v1beta/models/probe:generateContent", true
	}
	return nil, "", false
}

func toSample(ctx context.Context, label, format string, body []byte) sample {
	in, path, ok := inboundFor(format)
	if !ok {
		return sample{Label: label, SkipReason: "unsupported format " + format}
	}
	req, err := in.TransformRequest(ctx, &httpclient.Request{
		Method: "POST", Path: path, Body: body,
		Headers: map[string][]string{"Content-Type": {"application/json"}}, ContentType: "application/json",
	})
	if err != nil {
		return sample{Label: label, SkipReason: "transform failed: " + err.Error()}
	}
	if req.PreviousResponseID != nil && *req.PreviousResponseID != "" {
		return sample{Label: label, NoHistory: true}
	}
	return sample{Label: label, Messages: req.Messages}
}

func main() {
	format := flag.String("format", "", "file mode: anthropic|openai_chat|openai_responses|gemini")
	dsn := flag.String("dsn", "", "database mode: postgres DSN (read-only)")
	threadID := flag.String("thread", "", "database mode: threads.thread_id")
	traceID := flag.String("trace", "", "database mode: traces.trace_id")
	flag.Parse()

	ctx := context.Background()

	var samples []sample

	var err error

	switch {
	case *dsn != "":
		samples, err = loadFromDB(ctx, *dsn, *threadID, *traceID)
	case *format != "" && flag.NArg() > 0:
		samples, err = loadFromFiles(ctx, *format, flag.Args())
	default:
		fmt.Fprintln(os.Stderr, "usage:\n  chathistory-probe -format anthropic|openai_chat|openai_responses|gemini file1.json file2.json ...\n  chathistory-probe -dsn <postgres dsn> (-thread <thread_id> | -trace <trace_id>)")
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	report(samples)
}

func loadFromFiles(ctx context.Context, format string, files []string) ([]sample, error) {
	out := make([]sample, 0, len(files))

	for _, f := range files {
		body, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}

		out = append(out, toSample(ctx, f, format, body))
	}

	return out, nil
}

// loadFromDB 只执行 SELECT：按 created_at 读取线程或链路下的请求，必要时还原分块请求体。
func loadFromDB(ctx context.Context, dsn, threadID, traceID string) ([]sample, error) {
	if (threadID == "") == (traceID == "") {
		return nil, fmt.Errorf("specify exactly one of -thread or -trace")
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))

	return authz.RunAsHost(ctx, client, "chathistory probe read-only", func(hctx context.Context) ([]sample, error) {
		q := client.Request.Query()

		if threadID != "" {
			th, err := client.Thread.Query().Where(thread.ThreadIDEQ(threadID)).Only(hctx)
			if err != nil {
				return nil, fmt.Errorf("find thread: %w", err)
			}

			traces, err := client.Trace.Query().Where(trace.ThreadIDEQ(th.ID)).IDs(hctx)
			if err != nil {
				return nil, err
			}

			q.Where(request.TraceIDIn(traces...))
		} else {
			tr, err := client.Trace.Query().Where(trace.TraceIDEQ(traceID)).Only(hctx)
			if err != nil {
				return nil, fmt.Errorf("find trace: %w", err)
			}

			q.Where(request.TraceIDEQ(tr.ID))
		}

		rows, err := q.Order(ent.Asc(request.FieldCreatedAt), ent.Asc(request.FieldID)).All(hctx)
		if err != nil {
			return nil, err
		}

		out := make([]sample, 0, len(rows))

		for _, r := range rows {
			label := fmt.Sprintf("request#%d %s", r.ID, r.CreatedAt.Format(time.RFC3339))
			body := []byte(r.RequestBody)

			if r.RequestBodyChunked {
				full, err := biz.LoadChunkedRequestBody(hctx, client, r.ProjectID, r.ID, 0, r.RequestBody)
				if err != nil {
					out = append(out, sample{Label: label, SkipReason: "load chunked body: " + err.Error()})
					continue
				}

				body = full
			}

			out = append(out, toSample(hctx, label, r.Format, body))
		}

		return out, nil
	})
}

func report(samples []sample) {
	for _, s := range samples {
		switch {
		case s.SkipReason != "":
			fmt.Printf("%s: SKIPPED (%s)\n", s.Label, s.SkipReason)
		case s.NoHistory:
			fmt.Printf("%s: history not present in body (previous_response_id)\n", s.Label)
		}
	}

	for i := 1; i < len(samples); i++ {
		a, b := samples[i-1], samples[i]
		fmt.Printf("\n== %s -> %s\n", a.Label, b.Label)

		if a.SkipReason != "" || b.SkipReason != "" {
			fmt.Println("  not comparable: skipped request")
			continue
		}

		if a.NoHistory || b.NoHistory {
			fmt.Println("  history not present in body (previous_response_id), not compared")
			continue
		}

		printPair(comparePair(a.Messages, b.Messages))
	}
}

func printPair(r pairResult) {
	fmt.Printf("  non-answer messages in earlier request: %d (later: %d)\n", r.EarlierCount, r.LaterCount)

	if r.DivergedAt < 0 {
		fmt.Println("  PREFIX OK")
		return
	}

	fmt.Printf("  DIVERGED at %d, role=%s\n", r.DivergedAt, r.Role)
	fmt.Printf("    earlier: len=%d %q\n", r.Earlier.Length, r.Earlier.Preview)

	if r.DivergedAt < r.LaterCount {
		fmt.Printf("    later:   len=%d %q\n", r.Later.Length, r.Later.Preview)
	} else {
		fmt.Println("    later:   (message missing; later request is shorter)")
	}
}
