// 职责: 把客户端传来的字符串截到列的长度上限，避免超长值让 ent 校验失败、整条事件进死信。
// 关联文件:
//   internal/server/chathistory/resolve.go
//   internal/ent/migrate/schema.go
// 注意事项:
//   ent 的 MaxLen 按字节校验（len(s)），所以按字节截断，只在 UTF-8 字符边界处截，不截出半个字符。
//   PostgreSQL 的 varchar(n) 按字符计数，字节数不超过 n 时字符数一定不超过 n。
//   PostgreSQL 的 text/varchar 不接受 NUL 和非法 UTF-8（22021），jsonb 不接受 \u0000（22P05）；
//   这些值写进去会让事件进死信，而消息永远存不进去，之后每一轮都会被当成新消息再次失败。
//   所以写库的字符串一律经过 cleanText、jsonb 经过 cleanJSON；只清洗写入的值，content_hash/prefix_hash 仍按原消息计算。
//   长度上限从 migrate 生成的列定义读取，不在这里重复写数字；Size 为 0 的列（text）不截断。

package chathistory

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"entgo.io/ent/dialect/sql/schema"
)

// truncateUTF8 returns the longest prefix of s that fits in maxBytes without splitting a UTF-8 sequence.
// maxBytes <= 0 means unbounded.
func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}

	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}

	return s[:cut]
}

// cleanText removes NUL characters and replaces invalid UTF-8 with U+FFFD, the two things PostgreSQL text rejects.
func cleanText(s string) string {
	if strings.IndexByte(s, 0) >= 0 {
		s = strings.ReplaceAll(s, "\x00", "")
	}

	return strings.ToValidUTF8(s, "\uFFFD")
}

// cleanJSON returns b with NUL characters removed from every string and key and invalid UTF-8 replaced, so jsonb
// accepts it. b is returned unchanged when it needs no cleaning or is not valid JSON.
func cleanJSON(b []byte) []byte {
	if !bytes.Contains(b, []byte(`\u0000`)) && utf8.Valid(b) {
		return b
	}

	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()

	var v any
	if err := dec.Decode(&v); err != nil {
		return b
	}

	out, err := json.Marshal(cleanValue(v))
	if err != nil {
		return b
	}

	return out
}

func cleanValue(v any) any {
	switch x := v.(type) {
	case string:
		return cleanText(x)
	case []any:
		for i := range x {
			x[i] = cleanValue(x[i])
		}

		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[cleanText(k)] = cleanValue(val)
		}

		return out
	default:
		return v
	}
}

// fitColumn cleans s (cleanText) and truncates it to the size of column in table; unknown or unbounded columns are
// only cleaned.
func fitColumn(table *schema.Table, column, s string) string {
	s = cleanText(s)

	for _, c := range table.Columns {
		if c.Name == column {
			return truncateUTF8(s, int(c.Size))
		}
	}

	return s
}
