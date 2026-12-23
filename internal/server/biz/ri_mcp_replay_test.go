//go:build ri_local_replay

// 职责: 在无网络容器中通过只读数据管道回放命名空间正例和普通工具反例。
// 关联文件:
//   internal/server/biz/ri_context_mcp.go
//   internal/server/biz/ri_attribution_engine.go
// 注意事项: 只接收隔离环境的定向输入，不打印正文、工具名、服务名或调用标识。

package biz

import (
	"bufio"
	"encoding/base64"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestRIMCPReplay(t *testing.T) {
	if os.Getenv("RI_MCP_REPLAY") != "isolated-pipe" {
		t.Skip("requires explicit isolated replay")
	}
	type stats struct {
		engine                        *riAttributionEngine
		cache                         *riParseCache
		calls, results                map[string]bool
		count, definitions, withCalls int
	}
	groups := map[string]*stats{}
	for _, id := range []string{"18", "66"} {
		groups[id] = &stats{engine: newRIAttributionEngine(), cache: newRIParseCache(), calls: map[string]bool{}, results: map[string]bool{}}
	}
	chunks := map[string][]byte{}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 65536), 2<<20)
	for scanner.Scan() {
		line := strings.Split(scanner.Text(), "|")
		if len(line) != 5 {
			t.Fatal("bad pipe format")
		}
		if line[0] == "c" {
			buf, err := base64.StdEncoding.DecodeString(line[4])
			if err != nil {
				t.Fatal("bad chunk")
			}
			chunks[line[1]] = buf
			continue
		}
		g := groups[line[2]]
		if g == nil {
			t.Fatal("scope")
		}
		var body []byte
		if line[0] == "r" {
			size, err := strconv.Atoi(line[3])
			if err != nil || size > riMaxBody || size < 1 {
				t.Fatal("size")
			}
			body = make([]byte, 0, size)
			for _, k := range strings.Split(line[4], ",") {
				body = append(body, chunks[k]...)
			}
			if len(body) != size {
				t.Fatal("incomplete body")
			}
		} else {
			var err error
			body, err = base64.StdEncoding.DecodeString(line[4])
			if err != nil {
				t.Fatal("inline")
			}
		}
		g.count++
		blocks := fastRIContext(body, g.cache)
		if len(blocks) == 0 || len(blocks) > 8192 {
			t.Fatal("unsupported")
		}
		def, call := false, false
		for _, b := range blocks {
			switch b.Kind {
			case "mcp_definition":
				def = true
			case "mcp_call":
				call = true
				g.calls[b.CallID] = true
			case "mcp_result":
				g.results[b.CallID] = true
			}
		}
		if def {
			g.definitions++
		}
		if call {
			g.withCalls++
		}
		// Only test identity and allocation invariants, not customer billing.
		g.engine.add(riEngineCall(10000), traceGUID(1), g.count, blocks, false)
	}
	if scanner.Err() != nil {
		t.Fatal("pipe interrupted")
	}
	for _, id := range []string{"18", "66"} {
		g := groups[id]
		out := g.engine.result()
		var servers, unknown, tools, calls, def, args, results int
		for _, row := range out.Rows {
			if row.Dimension != "mcp" {
				continue
			}
			if row.Name == "" {
				unknown++
			} else {
				servers++
			}
			tools += row.Tools
			calls += row.Calls
			def += row.Definitions
			args += row.Arguments
			results += row.Results
		}
		t.Logf("trace=%s requests=%d advertised=%d with_calls=%d services=%d unnamed=%d tools=%d calls=%d ids=%d returns=%d", id, g.count, g.definitions, g.withCalls, servers, unknown, tools, calls, len(g.calls), len(g.results))
		if out.Truncated || out.First+out.Repeated != out.CoveredInput {
			t.Fatal("invalid coverage")
		}
		if id == "18" {
			if g.count != 57 || g.definitions != 57 || g.withCalls != 39 || len(g.calls) != 12 || len(g.results) != 12 || calls != 12 || servers < 1 || unknown != 0 || tools < 2 || def <= 0 || args <= 0 || results <= 0 {
				t.Fatal("namespace regression")
			}
			for k := range g.calls {
				if k == "" || !g.results[k] {
					t.Fatal("unmatched call")
				}
			}
		} else if g.count != 818 || g.definitions+g.withCalls+servers+unknown+calls+len(g.results) != 0 {
			t.Fatal("false positive")
		}
	}
}
