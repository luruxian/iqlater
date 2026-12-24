// 职责: 按 Harness 的 UTF-16 长度、内容块及消息开销估算请求内各文本块的原始 Token。
// 关联文件:
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/ri_fast_parse.go
// 注意事项: 拆分来源不增加协议开销。只计算文本，不把媒体、加密推理或工具回传所关联的参数当成新增文本。

package biz

import (
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

const (
	riRoleTokens  = 4
	riBlockTokens = 4
)

func riUTF16Length(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r > 0xffff {
			n++
		}
	}
	return n
}

func riTokens(units int) int { return (units + 3) / 4 }

// For validated JSON schemas and object-valued arguments, ignore formatting
// whitespace and count escaped characters as JSON.stringify would emit them.
func riJSONUnits(raw string, units int) int {
	quoted := false
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '"':
			quoted = !quoted
		case ' ', '\r', '\n', '\t':
			if !quoted {
				units--
			}
		case '\\':
			i++
			if i >= len(raw) {
				break
			}
			if raw[i] == '/' {
				units--
			} else if raw[i] == 'u' && i+4 < len(raw) {
				n, _ := strconv.ParseUint(raw[i+1:i+5], 16, 16)
				switch n {
				case '\b', '\f', '\n', '\r', '\t', '"', '\\':
					units -= 4
				default:
					if n >= 32 {
						units -= 5
					}
				}
				i += 4
			}
		}
	}
	return units
}

// Difference of cumulative ceilings keeps the sum exact across a split block,
// a system prompt joined by two newlines, or an entire tools array.
type riEstimateGroup struct{ units int }

func (g *riEstimateGroup) add(units, firstOverhead, separator int) int {
	before := g.units
	if before == 0 {
		g.units = units
		return riTokens(units) + firstOverhead
	}
	g.units += separator + units
	return riTokens(g.units) - riTokens(before)
}

func (c *riParseCache) estimateDefinition(b *riBlock, tools *riEstimateGroup, hide bool) {
	stats := c.measure(b.Text)
	if stats.units > 0 {
		units := riJSONUnits(b.Text, stats.units)
		if tools.units == 0 {
			units += 2 // []
		}
		b.TextBytes = len(b.Text)
		b.TextEstimate = tools.add(units, riBlockTokens, 1)
	}
	if hide || stats.hidden() {
		b.Fingerprint = riFingerprint(b.Text)
		b.Text = ""
	}
}

func (c *riParseCache) estimateCall(b *riBlock, name string, arg gjson.Result) {
	stats := c.measure(b.Arguments)
	units := stats.units
	if units > 0 {
		b.TextBytes = len(b.Arguments)
		if arg.IsObject() || arg.IsArray() {
			units = riJSONUnits(b.Arguments, units)
		}
	}
	b.TextEstimate = riTokens(c.measure(name).units) + riTokens(units) + riBlockTokens
	if stats.hidden() {
		b.Fingerprint = riFingerprint(b.Arguments)
		b.Arguments = ""
	}
}

// Tool output may have several original text blocks but only one drill-down.
// Measure before joining: display newlines and copied call arguments are free.
// dropped reports a non-empty text piece left out of Text (opaque, private
// envelope or binary); callers then keep the original JSON in Raw.
func (c *riParseCache) resultText(value gjson.Result, b *riBlock) (hasMedia, dropped bool) {
	var pieces []string
	add := func(part gjson.Result) {
		if part.IsObject() {
			switch part.Get("type").Str {
			case "text", "input_text", "output_text", "":
				if _, ok := c.attachment(part); ok {
					hasMedia = true
					return
				}
				hasMedia = hasMedia || part.Get("content").Exists()
				part = part.Get("text")
			default:
				hasMedia = true
				return
			}
		}
		if part.Type != gjson.String {
			hasMedia = true
			return
		}
		s := c.measure(part.Str)
		hasMedia = hasMedia || s.binary
		if s.units > 0 {
			b.TextBytes += len(part.Str)
			b.TextEstimate += riTokens(s.units) + riBlockTokens
		}
		if part.Str == "" {
			return
		}
		if s.hidden() {
			dropped = true
			return
		}
		pieces = append(pieces, part.Str)
	}
	if value.IsArray() {
		value.ForEach(func(_, part gjson.Result) bool { add(part); return true })
	} else {
		add(value)
	}
	b.Text = strings.Join(pieces, "\n")
	return hasMedia, dropped
}

func riAddRole(blocks []riBlock) {
	for i := range blocks {
		if blocks[i].TextEstimate > 0 {
			blocks[i].TextEstimate += riRoleTokens
			return
		}
	}
}
