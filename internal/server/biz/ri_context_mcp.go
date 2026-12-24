// 职责: 关联 Responses 的 MCP 命名空间、嵌套工具与平铺调用名。
// 关联文件:
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/ri_estimate.go
//   internal/server/biz/ri_attribution_engine_weights.go
// 注意事项: 只信任协议标记，不从正文、参数或 URL 猜服务名。拆开子定义时只分配一次父级开销。

package biz

import (
	"strings"

	"github.com/tidwall/gjson"
)

func riResolveTool(v gjson.Result, name, parent string, mcp bool) riToolOrigin {
	typ := v.Get("type").Str
	server := riVal(v, "server_label", "server_name")
	if server != "" && parent != "" && server != parent {
		return riToolOrigin{mcp: true}
	}
	if server == "" {
		server = parent
	}
	ns := riVal(v, "namespace", "function.namespace")
	if typ == "namespace" {
		ns, name = name, ""
	}
	if riIsMCP("", ns) {
		service, double := strings.CutPrefix(ns, "mcp__")
		if double {
			service = strings.TrimSuffix(service, "__")
		} else {
			service = strings.TrimSuffix(strings.TrimPrefix(ns, "mcp."), ".")
		}
		if service == "" || riSafeName(service) == "" || server != "" && server != service {
			return riToolOrigin{mcp: true}
		}
		mcp, server = true, service
	} else if typ == "namespace" && !mcp && server == "" {
		return riToolSource(ns, "", false)
	}
	return riToolSource(name, server, mcp || server != "" || riIsMCP(typ, name))
}

func (origin riToolOrigin) displayName(fallback string) string {
	if origin.mcp && origin.server != "" && origin.name != "" {
		return "mcp__" + origin.server + "__" + origin.name
	}
	return fallback
}

func appendToolNamespace(out []riBlock, tools gjson.Result, parent riBlock) []riBlock {
	if !tools.IsArray() {
		return append(out, parent)
	}
	start := len(out)
	var weight, childBytes int
	complete := true
	tools.ForEach(func(_, item gjson.Result) bool {
		if !item.IsObject() || len(out) >= 8192 || item.Get("type").Str == "namespace" {
			complete = false
			return false
		}
		name := riVal(item, "function.name", "name")
		origin := riResolveTool(item, name, parent.tool.server, parent.tool.mcp)
		if parent.tool.mcp && parent.tool.server == "" {
			origin = riToolOrigin{mcp: true}
		}
		b := riBlock{Kind: "tool_definition", Name: origin.displayName(riSafeName(name)), Evidence: "tool_schema", Format: "json", tool: origin, Bytes: len(item.Raw)}
		if origin.mcp {
			b.Kind, b.Evidence = "mcp_definition", "mcp_schema"
		}
		if parent.Text == "" || item.Get("server_url").Exists() {
			b.Fingerprint, b.Raw = riFingerprint(item.Raw), item.Raw
		} else {
			b.Text = item.Raw
		}
		// Temporary compact weights are replaced below by the parent's token budget.
		b.TextEstimate = riJSONUnits(item.Raw, riUTF16Length(item.Raw))
		weight += b.TextEstimate
		childBytes += b.Bytes
		out = append(out, b)
		return true
	})
	if !complete || weight <= 0 {
		return append(out[:start], parent)
	}
	out[start].Bytes += parent.Bytes - childBytes
	budget := riAnchor{raw: weight, target: parent.TextEstimate}
	for i := start; i < len(out); i++ {
		b := &out[i]
		b.TextEstimate = budget.take(b.TextEstimate)
		if parent.TextBytes > 0 {
			b.TextBytes = b.Bytes
		}
	}
	return out
}
