// 职责: 覆盖 Codex exec 的单调用、显式退出码、MCP 回传与拒绝误判的边界。
// 关联文件:
//   internal/server/biz/ri_codex_exec.go

package biz

import (
	"strings"
	"testing"
)

func TestRICodexExec(t *testing.T) {
	for script, want := range map[string]string{
		`const r = await tools.exec_command({cmd:"Get-Content -LiteralPath ./sample.txt"}); text(r.output);`:                    "exec_command",
		`const r = await tools.mcp__iqprobe__parcel({}); for (const c of r.content ?? []) if (c.type === "text") text(c.text);`: "mcp__iqprobe__parcel",
		`const r = await tools.exec_command({cmd:"exit 7"}); text(r.exit_code);`:                                                "exec_command",
		`text(await tools.mcp__iqprobe__parcel({"opts":[true,false,null,0.25,-7,{x:'Hi!'},]}));`:                                "mcp__iqprobe__parcel",
		`await tools.exec_command({cmd:'echo \'hello\' }); //',workdir:"C:\\Work"});`:                                           "exec_command",
		"let data = await tools.read({path:`test`})\ntext(data)":                                                                "read",
		`const result=await tools.exec_command({cmd:"pwd"});text(JSON.stringify(result))`:                                       "exec_command",
		`const x=await tools.list_mcp_resources({});`:                                                                           "list_mcp_resources",
		`await tools.read()`: "read",
	} {
		if got := riCodexExec(script); got != want {
			t.Errorf("%q: got %q, want %q", script, got, want)
		}
	}
}

func TestRICodexExecReject(t *testing.T) {
	for _, script := range []string{
		`text(ALL_TOOLS.filter(x => /parcel/i.test(x.name)));`,
		`// await tools.read({})`, `/* await tools.read({}) */`, `"await tools.read({})"`, `text("await tools.read({})")`,
		`const f=()=>await tools.read({})`, `if(ok) await tools.read({})`, `await tools.read({}) && false`,
		`await tools.read({});await tools.write({})`, `text(await tools.read({}));text(await tools.write({}))`,
		`await tools["read"]({})`, `await tools?.read({})`, `await tools.read({...opts})`, `await tools.read({k: await tools.write({})})`,
		`await tools.read({x:abc})`, `await tools.read({/* comment */})`, "await tools.read({x:`${tools.write({})}`})",
		`await tools.read({x:'unterminated})`, `await tools.read({k:[1,2})`, `await tools.read({}); // ignore`,
		`const r=await tools.read({}) text(r)`, `const r=await tools.read({});text(other)`, `const tools=await tools.read({})`,
		`const if=await tools.read({})`, "await tools.read({`path`:'x'})", `await tools.read({key: () => 'bad'})`,
		`const r=await tools.mcp__a__b({}); for (const c of r.content ?? []) if (c.type === "text") text(r.text);`,
		`await tools.mcp__iqprobe({})`, `await tools.mcp____read({})`, `await tools.mcp__sk_secret__read({})`, `await tools.constructor({})`,
		`await tools.read({k:` + strings.Repeat("[", 40) + strings.Repeat("]", 40) + `})`, strings.Repeat(" ", 65537) + `await tools.read({})`,
	} {
		if got := riCodexExec(script); got != "" {
			t.Errorf("unexpected tool: %q", got)
		}
	}
}

func TestRICodexExitCode(t *testing.T) {
	const head = "Script completed\nWall time 0.2 seconds\nOutput:\n\n"
	const cmd = `const r = await tools.exec_command({cmd:"exit 7"}); `
	const script = cmd + `text(r.exit_code);`
	for result, want := range map[string]int{head + "7": 7, head + "0\n": 0, strings.ReplaceAll(head+"-1\n", "\n", "\r\n"): -1} {
		if got, ok := riCodexExitCode(script, result); !ok || got != want {
			t.Errorf("want %d, got %d %t", want, got, ok)
		}
	}
	for _, code := range []string{cmd + `text(r.output);`, cmd + `text(r);`, cmd + `text(x.exit_code);`, cmd + `text(r.exit_code);text(7);`, `text(await tools.exec_command({}))`, `const r = await tools.mcp__a__query({}); text(r.exit_code);`} {
		if _, ok := riCodexExitCode(code, head+"7"); ok {
			t.Errorf("misclassified %q", code)
		}
	}
	for _, result := range []string{"7", head + "7.1", head + "7\n1", head + "foo\n7", head + "2147483648", head + "7\nlog", strings.Replace(head, "completed", "failed", 1) + "7"} {
		if _, ok := riCodexExitCode(script, result); ok {
			t.Errorf("misclassified output %q", result)
		}
	}
}
