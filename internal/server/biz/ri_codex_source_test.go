// 职责: 验证 Codex 技能目录、具名技能正文与独立图片包装的来源及拆块计量。
// 关联文件:
//   internal/server/biz/ri_context_parse_source.go
//   internal/server/biz/ri_context_parse.go
//   internal/server/biz/ri_estimate.go

package biz

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRICodexSourceSkills(t *testing.T) {
	const catalog = "<skills_instructions>\r\n## Skills\r\n### Available skills\r\n- iq-check: verify (file: /private/skills/iq-check/SKILL.md)\r\n</skills_instructions>"
	const skill = "<skill>\n<name>iq-check</name>\n<path>/private/skills/iq-check/SKILL.md</path>\n---\nname: iq-check\n---\n请检查 😀\n</skill>"
	for _, tc := range []struct {
		role, text string
		kinds      []string
	}{
		{"developer", "rules\n" + catalog + "\nmore", []string{"inject", "skill_catalog", "inject"}},
		{"user", catalog + "\n" + skill, []string{"skill_catalog", "skill"}},
		{"user", skill, []string{"skill"}},
		{"user", "<skill_instructions>\n### Available skills\n</skill_instructions>", []string{"skill"}},
		{"user", "<skills_instructions>run the check</skills_instructions>", []string{"skill"}},
		{"user", "Explain this example:\n" + catalog, []string{"user"}},
		{"user", "```xml\n" + skill + "\n```", []string{"user"}},
		{"assistant", catalog, []string{"assistant"}},
	} {
		text, err := json.Marshal(tc.text)
		require.NoError(t, err)
		body := []byte(`{"input":[{"role":"` + tc.role + `","content":` + string(text) + `}]}`)
		blocks := parseRIContext(body)
		require.Equal(t, blocks, fastRIContext(body, newRIParseCache()))
		var kinds []string
		var size, estimate int
		var full strings.Builder
		for _, b := range blocks {
			kinds = append(kinds, b.Kind)
			size += b.Bytes
			estimate += b.TextEstimate
			full.WriteString(b.Text)
			if b.Kind == "skill_catalog" {
				require.Empty(t, b.Name)
				require.Equal(t, "skill_catalog", b.Evidence)
			}
			if b.Kind == "skill" && strings.Contains(b.Text, "<name>iq-check</name>") {
				require.Equal(t, "iq-check", b.Name)
				require.Equal(t, "skill_injection", b.Evidence)
			}
		}
		require.Equal(t, tc.kinds, kinds)
		require.Equal(t, tc.text, full.String())
		require.Equal(t, len(gjson.GetBytes(body, "input.0").Raw), size)
		require.Equal(t, 8+(len(utf16.Encode([]rune(tc.text)))+3)/4, estimate)
		metadata, err := json.Marshal(blocks)
		require.NoError(t, err)
		require.NotContains(t, string(metadata), "private")
	}
}

func TestRICodexSourceImageMarkers(t *testing.T) {
	const open = `<image name=[Image #1] path="C:\private\slides 1.png">`
	const closeTag = `</image>`
	body := []byte(`{"input":[{"type":"message","role":"user","content":[
		{"type":"input_text","text":"<image name=[Image #1] path=\"C:\\private\\slides 1.png\">"},
		{"type":"input_image","image_url":"data:image/png;base64,QUJD"},
		{"type":"input_text","text":"</image>"},
		{"type":"input_text","text":"请解释😀"}]}]}`)
	blocks := parseRIContext(body)
	require.Equal(t, blocks, fastRIContext(body, newRIParseCache()))
	require.Len(t, blocks, 4)
	var size int
	for i, kind := range []string{"inject", "image", "inject", "user"} {
		require.Equal(t, kind, blocks[i].Kind)
		require.Empty(t, blocks[i].File)
		size += blocks[i].Bytes
	}
	require.Equal(t, len(gjson.GetBytes(body, "input.0").Raw), size)
	require.Equal(t, "attachment", blocks[1].Action)
	require.Equal(t, 8+(len(open)+3)/4, blocks[0].TextEstimate)
	require.Zero(t, blocks[1].TextEstimate)
	require.Equal(t, 4+(len(closeTag)+3)/4, blocks[2].TextEstimate)
	require.Equal(t, 6, blocks[3].TextEstimate)
	metadata, err := json.Marshal(blocks)
	require.NoError(t, err)
	require.NotContains(t, string(metadata), "private")
	require.NotContains(t, string(metadata), "slides")
	for _, text := range []string{"Explain " + open, open + " belongs to this example", "`</image>`", open + closeTag, "<image name=plain>", "<image name=[Image #1]>"} {
		parts := riSplitMessage(riMessageOrigin{kind: "user"}, text)
		require.Len(t, parts, 1)
		require.Equal(t, "user", parts[0].Kind)
	}
	require.Equal(t, "user", riSplitMessage(riMessageOrigin{kind: "user", explicit: true}, open)[0].Kind)
}
