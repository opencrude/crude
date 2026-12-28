package session

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"crude/agent/hostshell"
	"crude/agent/tools"
	"crude/types/command"
	"crude/types/setting"
)

func commandOutput(t *testing.T, tool, content string) string {
	t.Helper()
	result, ok := tools.ParseCommandResult(tool, content)
	if !ok || result.ExitCode == nil || *result.ExitCode != 0 {
		t.Fatalf("command failed: %q", content)
	}
	return strings.ReplaceAll(result.Output, "\r\n", "\n")
}

// The prompt and all three command tools follow the same live shell setting.
func TestAgentCommandsRunInTheConfiguredShellEndToEnd(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows shells")
	}
	cfg := mediaAttributionConfig("http://127.0.0.1:1", "shell-model", "openai")
	sess, err := NewWithSessionDir("agent-shell", cfg, t.TempDir(), filepath.Join(t.TempDir(), "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	sess.SetWorkDir(t.TempDir())
	setShell := func(id string) {
		sess.UpdateWorkspaceDefaults(setting.App{Accounts: cfg.Accounts, Agents: setting.Agents{Categories: ConfigToSettings(cfg).Agents.Categories, Shell: id}})
	}
	t.Run("explicit PowerShell stays available", func(t *testing.T) {
		shell := "pwsh"
		if !hostshell.ResolveAgent(shell).Usable() {
			shell = "powershell"
		}
		if !hostshell.ResolveAgent(shell).Usable() {
			t.Skip("PowerShell is not installed")
		}
		setShell(shell)
		if got := commandOutput(t, "execute_command", mustTool(t, sess, "execute_command", map[string]any{"command": "Write-Output 'powershell_ok'"})); got != "powershell_ok\n" {
			t.Fatalf("PowerShell output %q", got)
		}
		if got := commandOutput(t, "exec_command", mustTool(t, sess, "exec_command", map[string]any{"cmd": "Write-Output 'powershell_native'", "yield_time_ms": 30000})); got != "powershell_native\n" {
			t.Fatalf("PowerShell exec_command output %q", got)
		}
		if prompt := sess.systemPrompt(false); !strings.Contains(prompt, "write PowerShell") || strings.Contains(prompt, "write bash as on Linux") {
			t.Fatal("prompt did not describe native PowerShell")
		}
		checkAsyncToolCapture(t, sess, `
[Console]::Write('out1 '); [Console]::Error.Write('err1 ')
while (!(Test-Path -LiteralPath 'continue')) { Start-Sleep -Milliseconds 20 }
[Console]::Write('out2 '); [Console]::Error.Write('err2')
`)
	})

	t.Run("Auto prefers Git Bash", func(t *testing.T) {
		if !hostshell.ResolveAgent("git-bash").Usable() {
			t.Skip("Git Bash is not installed")
		}
		setShell(setting.AgentShellAuto)
		bash := `x='a\b\\c'; printf '%s\n' "$x" | sed 's/\\/\//g'; for f in 1 2; do echo "n$f"; done | tr '\n' ' '`
		want := "a/b//c\nn1 n2 "
		if got := commandOutput(t, "execute_command", mustTool(t, sess, "execute_command", map[string]any{"command": bash})); got != want {
			t.Fatalf("execute_command output %q; want %q", got, want)
		}
		if got := commandOutput(t, "exec_command", mustTool(t, sess, "exec_command", map[string]any{"cmd": bash, "yield_time_ms": 30000})); got != want {
			t.Fatalf("exec_command output %q; want %q", got, want)
		}
		// Exercise the real agent tool path, using the same shell inventory as
		// Settings, rather than duplicating Git Bash discovery in a test fixture.
		for _, tc := range []struct{ line, want string }{
			{`x='a\b\\c'; echo "$x"`, `a\b\\c` + "\n"},
			{`printf '%s\n' "C:\Users\name" | sed 's/\\/\//g'`, "C:/Users/name\n"},
			{`printf '%s|' "a b" 'c"d' e\\f; echo`, `a b|c"d|e\f|` + "\n"},
			{"echo one\necho two", "one\ntwo\n"},
			{"cat <<'EOF'\n$HOME \"q\" \\b\nEOF", "$HOME \"q\" \\b\n"},
			{`for f in a b; do echo "[$f]"; done | tr '\n' ' '; echo`, "[a] [b] \n"},
			{`printf 'héllo ✓\n' | grep -c ✓`, "1\n"},
		} {
			content := mustTool(t, sess, "execute_command", map[string]any{"command": tc.line})
			if got := commandOutput(t, "execute_command", content); got != tc.want {
				t.Errorf("%q: output %q; want %q", tc.line, got, tc.want)
			}
		}
		failed, err := sess.ExecuteToolForTest(t.Context(), "execute_command", map[string]any{
			"command": `test -n "$CRUDE_TEMP_DIR" && test -d "$CRUDE_TEMP_DIR" && echo temp_ok; exit 7`,
		})
		result, ok := tools.ParseCommandResult("execute_command", failed.Content)
		if err == nil || !ok || result.ExitCode == nil || *result.ExitCode != 7 || strings.ReplaceAll(result.Output, "\r\n", "\n") != "temp_ok\n" {
			t.Fatalf("temp dir and exit status: result=%q error=%v", failed.Content, err)
		}
		prompt := sess.systemPrompt(false)
		if !strings.Contains(prompt, "<shell>Git Bash (") || !strings.Contains(prompt, "write bash as on Linux") || strings.Contains(prompt, "Commands are cmd.exe") {
			t.Fatal("prompt does not describe Git Bash as the command shell")
		}
		checkAsyncToolCapture(t, sess, `
printf 'out1 '; printf 'err1 ' >&2
while [ ! -e continue ]; do sleep 0.02; done
printf 'out2 '; printf 'err2' >&2
`)
		if hostshell.ResolveAgent("pwsh").Usable() {
			override := mustTool(t, sess, "exec_command", map[string]any{"cmd": "Write-Output 'explicit_override'", "shell": "pwsh", "yield_time_ms": 30000})
			if got := commandOutput(t, "exec_command", override); got != "explicit_override\n" || sess.agentShell().ID != "git-bash" {
				t.Fatalf("per-call override changed Auto or ran in the wrong shell: %q, %+v", got, sess.agentShell())
			}
		}
	})

	setShell("cmd")
	if got := commandOutput(t, "execute_command", mustTool(t, sess, "execute_command", map[string]any{"command": "echo %OS%"})); strings.TrimSpace(got) != "Windows_NT" {
		t.Fatalf("after switching to Command Prompt, output %q", got)
	}
	if prompt := sess.systemPrompt(false); !strings.Contains(prompt, "Commands are cmd.exe") || strings.Contains(prompt, "write bash") {
		t.Fatal("prompt did not follow the shell setting")
	}
}

func TestAgentCommandsFollowShellChangesOnUnix(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("Unix shell switch fixture")
	}
	cfg := mediaAttributionConfig("http://127.0.0.1:1", "shell-model", "openai")
	sess, err := NewWithSessionDir("unix-agent-shell", cfg, t.TempDir(), filepath.Join(t.TempDir(), "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	sess.SetWorkDir(t.TempDir())
	for _, spec := range []struct{ id, versionVar string }{{"bash", "BASH_VERSION"}, {"zsh", "ZSH_VERSION"}} {
		t.Run(spec.id, func(t *testing.T) {
			shell := hostshell.ResolveAgent(spec.id)
			if !shell.Usable() {
				t.Skipf("%s is not installed", spec.id)
			}
			agents := ConfigToSettings(cfg).Agents
			agents.Shell = spec.id
			sess.UpdateWorkspaceDefaults(setting.App{Accounts: cfg.Accounts, Agents: agents})
			line := `test -n "$` + spec.versionVar + `" && printf 'configured\n'`
			for _, call := range []struct{ tool, param string }{{"execute_command", "command"}, {"exec_command", "cmd"}} {
				// A login shell may print the host's profile noise first; the
				// command's own output must still come last.
				if got := commandOutput(t, call.tool, mustTool(t, sess, call.tool, map[string]any{call.param: line})); !strings.HasSuffix(got, "configured\n") {
					t.Errorf("%s ran outside %s: %q", call.tool, spec.id, got)
				}
			}
			checkAsyncToolCapture(t, sess, `
test -n "$`+spec.versionVar+`" || exit 9
printf 'out1 '; printf 'err1 ' >&2
while [ ! -e continue ]; do sleep 0.02; done
printf 'out2 '; printf 'err2' >&2
`)
			if !strings.Contains(sess.systemPrompt(false), "<shell>"+shell.Label+" (") {
				t.Fatal("system prompt did not follow the configured tool shell")
			}
		})
	}
}

func TestAsyncCommandToolCaptureOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("covered by the Windows shell journey")
	}
	cfg := mediaAttributionConfig("http://127.0.0.1:1", "shell-model", "openai")
	sess, err := NewWithSessionDir("async-capture", cfg, t.TempDir(), filepath.Join(t.TempDir(), "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	sess.SetWorkDir(t.TempDir())
	checkAsyncToolCapture(t, sess, `
printf 'out1 '; printf 'err1 ' >&2
while [ ! -e continue ]; do sleep 0.02; done
printf 'out2 '; printf 'err2' >&2
`)
}

func checkAsyncToolCapture(t *testing.T, sess *Session, line string) {
	t.Helper()
	handle := "combined-" + sess.agentShell().ID
	dir := t.TempDir()
	mustTool(t, sess, "async_execute_command", map[string]any{"handle": handle, "command": line, "cwd": dir, "timeout_seconds": 25})
	info, ok := sess.asyncMgr.Check(handle)
	if !ok {
		t.Fatal("async command was not registered")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	await := func(status command.Status, size int) {
		t.Helper()
		for {
			_, count, current, changed, err := sess.asyncMgr.ObserveOutput(info.Ref(), 0, 64)
			if err != nil {
				t.Fatal(err)
			}
			if current.Status == status && count == size {
				return
			}
			if current.Status != command.Running || count > size {
				t.Fatalf("unexpected capture: %+v", current)
			}
			select {
			case <-changed:
			case <-ctx.Done():
				t.Fatalf("did not capture %d bytes while %s: %+v", size, status, current)
			}
		}
	}
	read := func(params map[string]any) command.Result {
		t.Helper()
		params["handle"] = handle
		content := mustTool(t, sess, "read_async_output", params)
		result, ok := tools.ParseCommandResult("read_async_output", content)
		if !ok {
			t.Fatalf("invalid output result: %s", content)
		}
		return result
	}
	await(command.Running, 10)
	live := read(map[string]any{"tail": true, "max_bytes": 5})
	if live.Output != "err1 " || live.Page == nil || live.Page.NextByte != 10 || live.OutputDescriptor.Status != command.Running {
		t.Fatalf("live tail = %+v", live)
	}
	if err := os.WriteFile(filepath.Join(dir, "continue"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	await(command.Completed, 19)
	if tail := read(map[string]any{"tail": true, "max_bytes": 9}).Output; tail != "out2 err2" {
		t.Fatalf("finished tail = %q", tail)
	}
	if head := read(map[string]any{"since_byte": 0, "max_bytes": 10}).Output; head != "out1 err1 " {
		t.Fatalf("head = %q", head)
	}
	if rest := read(map[string]any{"since_byte": live.Page.NextByte}).Output; rest != "out2 err2" {
		t.Fatalf("continuation = %q", rest)
	}
	path := filepath.Join(t.TempDir(), "unrelated.txt")
	if err := os.WriteFile(path, []byte("not captured output"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.ExecuteToolForTest(t.Context(), "read_async_output", map[string]any{"handle": path, "tail": true}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("a file path was accepted as an output handle: %v", err)
	}
}

func mustTool(t *testing.T, sess *Session, tool string, params map[string]any) string {
	t.Helper()
	result, err := sess.ExecuteToolForTest(t.Context(), tool, params)
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return result.Content
}
