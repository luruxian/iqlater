// 职责: 回归多媒体、封装字节、受限元数据和工具结果重复计算。
// 关联文件:
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/ri_media.go

package biz

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRIMediaWindow(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 15, 31))))
	enc := base64.StdEncoding.EncodeToString(buf.Bytes())
	src := `{"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,` + enc + `"},{"type":"input_text","text":"汉字abcdx"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + enc + `"}},{"type":"image_url","image_url":{"url":"https://private.example/picture?v=SECRET"}},{"type":"input_file","file_data":"data:application/pdf;base64,SGk="},{"type":"input_audio","input_audio":{"data":"YQ==","format":"wav"}},{"type":"input_video","video_url":"https://private.example/secret"},{"type":"thinking","thinking":"SECRET"},{"type":"new_thing","text":"SECRET"}]}]}`
	b := parseRIContext([]byte(src))
	require.Len(t, b, 9)
	size := 0
	for i, k := range []string{"image", "user", "image", "image", "file", "audio", "video", "opaque", "other"} {
		require.Equal(t, k, b[i].Kind)
		size += b[i].Bytes
		require.Positive(t, b[i].Bytes)
		if k != "user" {
			require.Zero(t, b[i].TextBytes)
			require.Zero(t, b[i].TextEstimate)
			require.Empty(t, b[i].Text+b[i].Arguments)
			require.NotEmpty(t, b[i].Fingerprint)
			require.NotEmpty(t, b[i].Evidence)
		}
	}
	require.Equal(t, len(gjson.Get(src, "input.0").Raw), size)
	require.Equal(t, 10, b[1].TextEstimate)
	require.Equal(t, 11, b[1].TextBytes)
	require.Equal(t, 15, b[0].Width)
	require.Equal(t, 31, b[0].Height)
	require.Equal(t, buf.Len(), b[0].DecodedBytes)
	require.Equal(t, b[0].Fingerprint, b[2].Fingerprint)
	require.Equal(t, "media_reference", b[3].Evidence)
	require.Zero(t, b[3].DecodedBytes)
	require.Equal(t, 2, b[4].DecodedBytes)
	require.Equal(t, "audio/wav", b[5].MediaType)
	require.Equal(t, 1, b[5].DecodedBytes)
	raw, err := json.Marshal(b)
	require.NoError(t, err)
	for _, secret := range []string{"private.example", "SECRET", enc, b[0].Fingerprint} {
		require.NotContains(t, string(raw), secret)
	}
}

func TestRIMediaNestedTool(t *testing.T) {
	src := `{"messages":[{"role":"assistant","content":[{"type":"mcp_tool_use","id":"a","name":"read","input":{"path":"test.csv"}}]},{"role":"user","content":[{"type":"mcp_tool_result","tool_use_id":"a","content":[{"type":"text","text":"ok"},{"type":"image","source":{"type":"base64","media_type":"image/jpeg","data":"YWJj"}},{"type":"document","source":{"type":"url","url":"https://private.example/x"}}]}]}]}`
	b := parseRIContext([]byte(src))
	require.Len(t, b, 4)
	require.Equal(t, "mcp_call", b[0].Kind)
	require.Equal(t, len(`{"path":"test.csv"}`), b[0].TextBytes)
	require.Equal(t, "mcp_result", b[1].Kind)
	require.Equal(t, 2, b[1].TextBytes)
	require.Equal(t, 9, b[1].TextEstimate)
	require.Equal(t, "image", b[2].Kind)
	require.Equal(t, "file", b[3].Kind)
	require.Equal(t, len(gjson.Get(src, "messages.1").Raw), b[1].Bytes+b[2].Bytes+b[3].Bytes)
	require.Equal(t, "tool_attachment", b[2].Action)
	require.Zero(t, b[2].TextEstimate)
	require.Zero(t, b[3].TextEstimate)
	b = parseRIContext([]byte(`{"input":[{"type":"function_call_output","output":"[{\"type\":\"image\",\"data\":\"YWJj\"}]"}]}`))
	require.Len(t, b, 2)
	require.Empty(t, b[0].Text)
	require.Equal(t, "image", b[1].Kind)
}

func TestRIMediaLimits(t *testing.T) {
	for _, s := range []string{"=", "*invalid=", "a", "a===", "AA=", "YY===", "===", ""} {
		_, ok := riBase64Size(s)
		require.False(t, ok, s)
	}
	x := strings.Repeat("QUJD", 1<<18)
	b := parseRIContext([]byte(`{"input":[{"type":"input_image","image_url":"data:image/png;base64,` + x + `"},{"type":"input_image","image_url":"data:image/png;base64,INVALID!"}]}`))
	require.Len(t, b, 2)
	require.Equal(t, 786432, b[0].DecodedBytes)
	require.Zero(t, b[0].Width)
	require.Zero(t, b[0].TextBytes)
	require.Equal(t, "invalid_base64", b[1].Evidence)
	data := parseRIContext([]byte(`{"tools":[{"name":"read"}],"messages":[{"role":"assistant","reasoning_content":"SECRET","content":"hello"}]}`))
	require.Len(t, data, 3)
	require.Equal(t, len(`{"name":"read"}`), data[0].TextBytes)
	require.Equal(t, "opaque", data[1].Kind)
	require.Empty(t, data[1].Text)
	require.Equal(t, 5, data[2].TextBytes)
}
