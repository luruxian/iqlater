// 职责: 把客户端传来的字符串截到列的长度上限，避免超长值让 ent 校验失败、整条事件进死信。
// 关联文件:
//   internal/server/chathistory/resolve.go
//   internal/ent/migrate/schema.go
// 注意事项:
//   ent 的 MaxLen 按字节校验（len(s)），所以按字节截断，只在 UTF-8 字符边界处截，不截出半个字符。
//   PostgreSQL 的 varchar(n) 按字符计数，字节数不超过 n 时字符数一定不超过 n。
//   长度上限从 migrate 生成的列定义读取，不在这里重复写数字；Size 为 0 的列（text）不截断。

package chathistory

import (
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

// fitColumn truncates s to the size of column in table; unknown or unbounded columns keep s unchanged.
func fitColumn(table *schema.Table, column, s string) string {
	for _, c := range table.Columns {
		if c.Name == column {
			return truncateUTF8(s, int(c.Size))
		}
	}

	return s
}
