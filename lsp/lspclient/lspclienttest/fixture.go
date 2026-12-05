package lspclienttest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"crude/insight/catalog"
	"crude/internal/fileuri"
)

// FixturePack defines two languages that no Crude Go code and no built-in
// catalog entry knows. "fixturelang" has a server that checks the whole
// project; "fixturemissing" names a server that is not installed.
// FixturePack is the catalog pack of the fixture languages.
const FixturePack = `{
  "format": 1,
  "languages": [
    {"id": "fixturelang", "name": "Fixture", "extensions": [".fxl"], "lsp_language_id": "fixturelang",
      "roots": ["fixture.project"], "servers": ["fixture-ls"], "comment_tokens": [";;"]},
    {"id": "fixturemissing", "name": "Fixture Missing", "extensions": [".fxm"], "lsp_language_id": "fixturemissing",
     "servers": ["fixture-absent"]}
  ],
  "servers": [
      {"id": "fixture-ls", "command": "fixture-ls", "diagnostic_scope": "project",
       "args": ["-test.run=^TestFixtureLanguageServerHelper$"], "environment": {"CRUDE_FIXTURE_LS":"1"}},
    {"id": "fixture-absent", "command": "crude-fixture-server-that-is-not-installed"}
  ]
}`

// UseFixturePack loads the fixture pack for one test and restores the
// embedded catalog afterwards.
func UseFixturePack(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "fixture.json"), []byte(FixturePack), 0o644); err != nil {
		t.Fatal(err)
	}
	if problems := catalog.UsePacks(dir); len(problems) != 0 {
		t.Fatalf("fixture pack rejected: %+v", problems)
	}
	t.Cleanup(func() { catalog.UsePacks(filepath.Join(dir, "none")) })
}

// ServeFixture speaks the fixture language server on standard input and output.
// It reports an error for every line that contains ERROR in any .fxl file under
// the root, for files nobody opened, and checks again when files change. A
// test binary runs it from a TestFixtureLanguageServerHelper test that the
// FixturePack server names.
func ServeFixture() {
	in := bufio.NewReader(os.Stdin)
	write := func(message any) {
		data, _ := json.Marshal(message)
		fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(data), data)
	}
	legacy := os.Getenv("CRUDE_FIXTURE_MODE") == "document-push"
	root := ""
	check := func() {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || filepath.Ext(path) != ".fxl" {
				return nil
			}
			data, _ := os.ReadFile(path)
			diagnostics := []any{}
			for line, text := range strings.Split(string(data), "\n") {
				if col := strings.Index(text, "ERROR"); col >= 0 {
					diagnostics = append(diagnostics, map[string]any{"severity": 1, "message": "fixture error",
						"range": map[string]any{"start": map[string]any{"line": line, "character": col}, "end": map[string]any{"line": line, "character": col + 5}}})
				}
			}
			uri := fileuri.FromPath(path)
			write(map[string]any{"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": uri, "diagnostics": diagnostics}})
			return nil
		})
	}
	for {
		length := 0
		for {
			line, err := in.ReadString('\n')
			if err != nil {
				os.Exit(0)
			}
			if line == "\r\n" {
				break
			}
			if strings.HasPrefix(line, "Content-Length:") {
				length, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Content-Length:")))
			}
		}
		data := make([]byte, length)
		if _, err := io.ReadFull(in, data); err != nil {
			os.Exit(0)
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				RootURI      string `json:"rootUri"`
				TextDocument struct {
					URI     string `json:"uri"`
					Version int    `json:"version"`
				} `json:"textDocument"`
			} `json:"params"`
		}
		if json.Unmarshal(data, &msg) != nil {
			os.Exit(2)
		}
		switch msg.Method {
		case "initialize":
			if path, err := fileuri.ToPath(msg.Params.RootURI); err == nil {
				root = path
			}
			if trace := os.Getenv("CRUDE_FIXTURE_TRACE"); trace != "" {
				f, err := os.OpenFile(trace, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
				if err != nil {
					os.Exit(3)
				}
				_, _ = fmt.Fprintln(f, root)
				_ = f.Close()
			}
			switch os.Getenv("CRUDE_FIXTURE_MODE") {
			case "fail_initialize":
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32603, "message": "fixture initialization refused"}})
				continue
			case "stall_initialize":
				// Keep reading so shutdown can still join this exact process.
				continue
			}
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"capabilities": map[string]any{}}})
		case "initialized", "workspace/didChangeWatchedFiles":
			if !legacy {
				check()
			}
		case "textDocument/didOpen", "textDocument/didChange":
			if legacy {
				d := msg.Params.TextDocument
				write(map[string]any{"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": d.URI, "version": d.Version, "diagnostics": []any{}}})
			}

		case "exit":
			os.Exit(0)
		default:
			if len(msg.ID) > 0 {
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
			}
		}
	}
}
