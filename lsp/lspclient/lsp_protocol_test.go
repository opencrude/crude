package lspclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"crude/lsp/lspcompletion"
	"crude/text/snippet"
	"crude/types/insight"

	"github.com/charmbracelet/x/powernap/pkg/lsp"
	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
)

// The helper exercises the real framed subprocess path, without installing or
// starting a language server. Hover serves as a FIFO barrier and trace query.
func TestProtocolServerHelper(t *testing.T) {
	mode := os.Getenv("CRUDE_PROTOCOL_HELPER")
	if mode == "" {
		return
	}
	r := bufio.NewReader(os.Stdin)
	write := func(message any) {
		data, err := json.Marshal(message)
		if err != nil {
			os.Exit(2)
		}
		if _, err := fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n%s", len(data), data); err != nil {
			os.Exit(2)
		}
	}
	var trace []map[string]any
	versions := map[string]float64{}
	pulled := map[string]bool{}
	for {
		length := 0
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				os.Exit(0)
			}
			if line == "\r\n" {
				break
			}
			if after, ok := strings.CutPrefix(line, "Content-Length:"); ok {
				length, _ = strconv.Atoi(strings.TrimSpace(after))
			}
		}
		data := make([]byte, length)
		if _, err := io.ReadFull(r, data); err != nil {
			os.Exit(0)
		}
		var msg map[string]any
		if json.Unmarshal(data, &msg) != nil {
			os.Exit(2)
		}
		var original struct {
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(data, &original) != nil {
			os.Exit(2)
		}
		// The trace travels back as a hover answer, which the client bounds.
		// A message larger than any fixture inspects keeps only its method.
		if len(data) > 64<<10 {
			trace = append(trace, map[string]any{"method": msg["method"], "bytes": len(data)})
		} else {
			trace = append(trace, msg)
		}
		method, _ := msg["method"].(string)
		switch method {
		case "initialize":
			if strings.HasPrefix(mode, "evidence") {
				_, _ = fmt.Fprint(os.Stderr, "server could not load configuration\n")
				write(map[string]any{"jsonrpc": "2.0", "method": "window/showMessage", "params": map[string]any{"type": 1, "message": "Missing build tool"}})
				write(map[string]any{"jsonrpc": "2.0", "method": "window/logMessage", "params": map[string]any{"type": 2, "message": "Using incomplete project context"}})
				write(map[string]any{"jsonrpc": "2.0", "method": "window/logMessage", "params": map[string]any{"type": 3, "message": "normal chatter"}})
				if mode == "evidence-fail" {
					write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "error": map[string]any{"code": -32603, "message": "initialization refused"}})
					continue
				}
			}
			cwd, _ := os.Getwd()
			trace = append(trace, map[string]any{"cwd": cwd})
			// Notification before the initialize response catches the old mu
			// lock spanning Initialize (the response reader deadlocked).
			write(map[string]any{"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": "file:///initial.go", "diagnostics": []any{}}})
			if mode == "cancel" {
				_ = os.WriteFile(os.Getenv("CRUDE_PROTOCOL_READY"), []byte("ready"), 0600)
				continue
			}
			capabilities := map[string]any{"definitionProvider": true, "textDocumentSync": 1}
			if mode == "sync-incremental" {
				capabilities["textDocumentSync"] = map[string]any{"change": 2, "openClose": true}
			}
			if mode != "completion-unsupported" {
				capabilities["completionProvider"] = map[string]any{
					"resolveProvider": strings.HasPrefix(mode, "completion-") && mode != "completion-no-resolve",
				}
			}
			if strings.HasPrefix(mode, "signature") {
				capabilities["signatureHelpProvider"] = map[string]any{"triggerCharacters": []string{"(", ","}}
			}
			if mode == "assistance-context" {
				capabilities["completionProvider"] = map[string]any{"triggerCharacters": []string{":", "@"}}
				capabilities["signatureHelpProvider"] = map[string]any{"triggerCharacters": []string{"?"}, "retriggerCharacters": []string{";"}}
			}
			if strings.HasPrefix(mode, "semantic-") {
				switch mode {
				case "semantic-full":
					capabilities["semanticTokensProvider"] = map[string]any{"legend": map[string]any{"tokenTypes": []string{"variable", "parameter"}, "tokenModifiers": []string{"declaration"}}, "full": map[string]any{"delta": true}, "range": true}
				case "semantic-range":
					capabilities["semanticTokensProvider"] = map[string]any{"legend": map[string]any{"tokenTypes": []string{"variable"}, "tokenModifiers": []string{}}, "range": true}
				case "semantic-invalid":
					capabilities["semanticTokensProvider"] = map[string]any{"legend": map[string]any{"tokenTypes": []string{"variable", "variable"}, "tokenModifiers": []string{}}, "full": true}
				}
			}
			if strings.HasPrefix(mode, "rename-") {
				capabilities["renameProvider"] = true
			}
			switch mode {
			case "pull-static", "pull-refresh":
				capabilities["diagnosticProvider"] = map[string]any{"identifier": "fixture", "interFileDependencies": true, "workspaceDiagnostics": false}
			case "pull-silent":
				capabilities["diagnosticProvider"] = map[string]any{"interFileDependencies": false, "workspaceDiagnostics": false}
			case "pull-command-report":
				capabilities["executeCommandProvider"] = map[string]any{"commands": []string{"fixture.readDiagnostic"}}
			case "pull-workspace", "pull-workspace-malformed":
				capabilities["diagnosticProvider"] = map[string]any{"identifier": "ws", "interFileDependencies": false, "workspaceDiagnostics": true}
			}
			write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": map[string]any{"capabilities": capabilities}})
		case "initialized":
			if mode == "pull-dynamic" {
				write(map[string]any{"jsonrpc": "2.0", "id": "register-1", "method": "client/registerCapability", "params": map[string]any{"registrations": []any{
					map[string]any{"id": "config-sub", "method": "workspace/didChangeConfiguration"},
					map[string]any{"id": "pull-go", "method": "textDocument/diagnostic", "registerOptions": map[string]any{
						"identifier": "dyn", "documentSelector": []any{map[string]any{"language": "go"}}, "interFileDependencies": false, "workspaceDiagnostics": false}},
				}}})
				write(map[string]any{"jsonrpc": "2.0", "id": "register-2", "method": "client/registerCapability", "params": map[string]any{"registrations": []any{
					map[string]any{"id": "watch", "method": "workspace/didChangeWatchedFiles", "registerOptions": map[string]any{}},
				}}})
			}
			if mode == "scoped-configuration" {
				root, _ := os.Getwd()
				scope := func(rel string) string { return string(protocol.URIFromPath(filepath.Join(root, rel))) }
				write(map[string]any{"jsonrpc": "2.0", "id": "configuration", "method": "workspace/configuration",
					"params": map[string]any{"items": []any{
						map[string]any{"scopeUri": scope("module-a/main.go"), "section": "engine.mode"},
						map[string]any{"scopeUri": scope("module-b/main.go"), "section": "engine.mode"},
						map[string]any{"scopeUri": scope("module-a-other/main.go"), "section": "engine.mode"},
						map[string]any{"scopeUri": scope("module-a/main.go"), "section": "engine.rootOnly"},
						map[string]any{"scopeUri": "", "section": "engine.mode"},
						map[string]any{"section": "engine.mode"},
					}}})
				continue
			}
			write(map[string]any{"jsonrpc": "2.0", "id": "configuration", "method": "workspace/configuration", "params": map[string]any{"items": []any{map[string]any{"section": "python.analysis"}, map[string]any{"section": "missing"}, map[string]any{"section": ""}}}})
		case "textDocument/hover":
			if mode == "environment" {
				_, unknown := os.LookupEnv("CRUDE_ANALYZER_UNKNOWN_FIXTURE")
				data, _ := json.Marshal(map[string]any{"unknownPresent": unknown,
					"explicit": os.Getenv("CRUDE_ANALYZER_EXPLICIT_FIXTURE")})
				write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": map[string]any{
					"contents": map[string]any{"kind": "plaintext", "value": string(data)}}})
				continue
			}
			if mode == "stale" {
				root, _ := os.Getwd()
				_ = os.WriteFile(filepath.Join(root, "requested"), nil, 0600)
				for {
					if _, err := os.Stat(filepath.Join(root, "release")); err == nil {
						break
					}
					time.Sleep(time.Millisecond)
				}
			}
			data, _ := json.Marshal(trace)
			write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": map[string]any{"contents": map[string]any{"kind": "plaintext", "value": string(data)}}})
			if mode == "stdout-death" {
				_ = os.Stdout.Close()
				for {
					time.Sleep(time.Hour)
				}
			}
		case "textDocument/semanticTokens/full":
			write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": json.RawMessage(`{"resultId":"exact","data":[0,0,1,0,0]}`)})
		case "textDocument/semanticTokens/full/delta":
			write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": json.RawMessage(`{"resultId":"next","edits":[{"start":0,"deleteCount":1,"data":[0]}]}`)})
		case "textDocument/semanticTokens/range":
			write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": json.RawMessage(`{"data":[0,0,1,0,0]}`)})
		case "textDocument/signatureHelp":
			if mode == "signature-stale" {
				root, _ := os.Getwd()
				_ = os.WriteFile(filepath.Join(root, "requested"), nil, 0600)
				for {
					if _, err := os.Stat(filepath.Join(root, "release")); err == nil {
						break
					}
					time.Sleep(time.Millisecond)
				}
			}
			if mode == "signature-empty" {
				write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": nil})
				continue
			}
			write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": map[string]any{
				"signatures": []any{
					map[string]any{"label": "join(😀: str, tail: str)", "documentation": "Join two values.",
						"parameters": []any{map[string]any{"label": []int{5, 12}}, map[string]any{"label": "tail: str", "documentation": map[string]any{"kind": "markdown", "value": "**Remaining** text"}}}},
					map[string]any{"label": "join(first: str)", "activeParameter": 0, "parameters": []any{map[string]any{"label": "first: str"}}},
				}, "activeSignature": 0, "activeParameter": 1,
			}})
		case "textDocument/rename":
			if mode == "rename-stale" || mode == "rename-stale-null" {
				root, _ := os.Getwd()
				_ = os.WriteFile(filepath.Join(root, "requested"), nil, 0600)
				for {
					if _, err := os.Stat(filepath.Join(root, "release")); err == nil {
						break
					}
					time.Sleep(time.Millisecond)
				}
			}
			raw := renameProtocolResponse(mode, msg["params"].(map[string]any)["textDocument"].(map[string]any)["uri"].(string))
			write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": json.RawMessage(raw)})
		case "textDocument/definition":
			uri := msg["params"].(map[string]any)["textDocument"].(map[string]any)["uri"]
			write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": []any{
				map[string]any{"targetUri": uri, "targetRange": map[string]any{"start": map[string]any{"line": 0, "character": 0}, "end": map[string]any{"line": 0, "character": 4}}, "targetSelectionRange": map[string]any{"start": map[string]any{"line": 0, "character": 3}, "end": map[string]any{"line": 0, "character": 4}}},
			}})
		case "textDocument/completion":
			if strings.HasPrefix(mode, "completion-") {
				if mode == "completion-stale" {
					completionProtocolGate()
				}
				if mode == "completion-error" {
					write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "error": map[string]any{"code": -32601, "message": "completion unavailable"}})
					continue
				}
				write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": completionProtocolResponse(mode)})
				continue
			}
			write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": []any{
				map[string]any{"label": "color", "insertTextFormat": 2, "textEdit": map[string]any{"range": map[string]any{"start": map[string]any{"line": 0, "character": 3}, "end": map[string]any{"line": 0, "character": 4}}, "newText": "${1|red,blue|};$0"}},
				map[string]any{"label": "unsafe", "insertTextFormat": 2, "insertText": "$TM_FILENAME"},
			}})
		case "completionItem/resolve":
			trace = append(trace, map[string]any{"resolveOriginal": string(original.Params)})
			if mode == "completion-resolve-stale" {
				completionProtocolGate()
			}
			if mode == "completion-resolve-error" {
				write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "error": map[string]any{"code": -32602, "message": "unknown original completion"}})
				continue
			}
			result := completionProtocolResolved(original.Params, mode)
			write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": result})
		case "textDocument/documentSymbol":
			write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": []any{map[string]any{"name": "symbol", "kind": 12, "range": map[string]any{"start": map[string]any{"line": 0, "character": 3}, "end": map[string]any{"line": 0, "character": 4}}, "selectionRange": map[string]any{"start": map[string]any{"line": 0, "character": 3}, "end": map[string]any{"line": 0, "character": 4}}}}})
		case "shutdown":
			write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": nil})
		case "exit":
			os.Exit(0)
		case "textDocument/diagnostic":
			params := msg["params"].(map[string]any)
			uri := params["textDocument"].(map[string]any)["uri"].(string)
			identifier, _ := params["identifier"].(string)
			resultID := fmt.Sprintf("r%v", versions[uri])
			// A stalled batch of open documents must not prevent a later
			// request for a closed file that the server can still check.
			if mode == "pull-silent" && versions[uri] != 0 {
				if strings.HasSuffix(uri, "/empty.s") && pulled[uri] {
					write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": map[string]any{"kind": "full", "items": []any{}}})
				}
				pulled[uri] = true
				continue
			}
			if mode == "pull-refresh" && !pulled["retriggered"] {
				pulled["retriggered"] = true
				write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "error": map[string]any{"code": -32802, "message": "busy", "data": map[string]any{"retriggerRequest": true}}})
				continue
			}
			if previous, _ := params["previousResultId"].(string); previous == resultID {
				write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": map[string]any{"kind": "unchanged", "resultId": resultID}})
			} else {
				write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": map[string]any{"kind": "full", "resultId": resultID, "items": []any{
					map[string]any{"range": map[string]any{"start": map[string]any{"line": 0, "character": 0}, "end": map[string]any{"line": 0, "character": 1}},
						"message": fmt.Sprintf("pulled v%v %s %s", versions[uri], identifier, filepath.Base(uri)), "severity": 1, "data": map[string]any{"fix": 1}},
				}}})
			}
			if mode == "pull-refresh" && !pulled["refreshed"] {
				pulled["refreshed"] = true
				write(map[string]any{"jsonrpc": "2.0", "id": "refresh-1", "method": "workspace/diagnostic/refresh"})
			}
		case "workspace/executeCommand":
			params := msg["params"].(map[string]any)
			if mode != "pull-command-report" || params["command"] != "fixture.readDiagnostic" {
				write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "error": map[string]any{"code": -32601, "message": "unexpected command"}})
				continue
			}
			uri := params["arguments"].([]any)[0].(string)
			items := []any{}
			if versions[uri] == 1 {
				items = append(items, json.RawMessage(`{"start":{"line":1,"offset":2},"end":{"line":1,"offset":4},"category":"error","text":"correlated finding","code":19}`))
			}
			write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": map[string]any{"success": true, "body": items}})
		case "workspace/diagnostic":
			params := msg["params"].(map[string]any)
			root, _ := os.Getwd()
			closed := func(name string) string { return string(protocol.URIFromPath(filepath.Join(root, name))) }
			item := func(uri, kind, resultID, message string) map[string]any {
				report := map[string]any{"uri": uri, "kind": kind, "resultId": resultID, "version": nil}
				if kind == "full" {
					report["items"] = []any{map[string]any{"range": map[string]any{"start": map[string]any{"line": 0, "character": 0}, "end": map[string]any{"line": 0, "character": 1}}, "message": message, "severity": 1}}
				}
				return report
			}
			if !pulled["workspace"] {
				pulled["workspace"] = true
				write(map[string]any{"jsonrpc": "2.0", "method": "$/progress", "params": map[string]any{"token": params["partialResultToken"],
					"value": map[string]any{"items": []any{item(closed("closed-a.go"), "full", "a1", "closed a")}}}})
				items := []any{item(closed("closed-b.go"), "full", "b1", "closed b")}
				for uri := range versions {
					items = append(items, item(uri, "full", "open", "workspace report for an open file"))
				}
				write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": map[string]any{"items": items}})
				continue
			}
			if mode == "pull-workspace-malformed" && !pulled["sent malformed workspace"] {
				pulled["sent malformed workspace"] = true
				write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": map[string]any{}})
				continue
			}
			write(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": map[string]any{"items": []any{item(closed("closed-a.go"), "unchanged", "a1", "")}}})
		case "textDocument/didOpen":
			if doc := msg["params"].(map[string]any)["textDocument"].(map[string]any); strings.HasPrefix(mode, "pull-") {
				versions[doc["uri"].(string)] = doc["version"].(float64)
				if mode == "pull-silent" {
					if strings.HasSuffix(doc["uri"].(string), "/empty.s") {
						write(map[string]any{"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": doc["uri"], "version": doc["version"], "diagnostics": []any{}}})
						continue
					}
					write(map[string]any{"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": doc["uri"], "version": doc["version"], "diagnostics": []any{
						map[string]any{"range": map[string]any{"start": map[string]any{"line": 0, "character": 0}, "end": map[string]any{"line": 0, "character": 1}}, "message": "pushed", "severity": 2}}}})
				}
				continue
			}
			if strings.HasPrefix(mode, "publication-") {
				doc := msg["params"].(map[string]any)["textDocument"].(map[string]any)
				if mode == "publication-on-reopen" {
					if doc["version"].(float64) > 1 {
						writeProtocolPublications(write, "publication-unversioned", doc)
						writeProtocolPublications(write, "publication-versioned", doc)
					}
					continue
				}
				writeProtocolPublications(write, mode, doc)
				continue
			}
			if mode != "progress" {
				continue
			}
			// Report progress the way gopls does: create, begin, publish while
			// still loading, then end. Only the post-end state is settled.
			doc := msg["params"].(map[string]any)["textDocument"].(map[string]any)
			write(map[string]any{"jsonrpc": "2.0", "id": "progress-create", "method": "window/workDoneProgress/create", "params": map[string]any{"token": 7}})
			write(map[string]any{"jsonrpc": "2.0", "method": "$/progress", "params": map[string]any{"token": 7, "value": map[string]any{"kind": "begin", "title": "Loading packages"}}})
			write(map[string]any{"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": doc["uri"], "version": doc["version"], "diagnostics": []any{map[string]any{"range": map[string]any{"start": map[string]any{"line": 0, "character": 0}, "end": map[string]any{"line": 0, "character": 1}}, "message": "could not import (loading)", "severity": 1}}}})
			time.Sleep(50 * time.Millisecond)
			write(map[string]any{"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": doc["uri"], "version": doc["version"], "diagnostics": []any{map[string]any{"range": map[string]any{"start": map[string]any{"line": 0, "character": 8}, "end": map[string]any{"line": 0, "character": 9}}, "message": "undefined: y", "severity": 1, "source": "compiler", "code": "UndeclaredName"}}}})
			write(map[string]any{"jsonrpc": "2.0", "method": "$/progress", "params": map[string]any{"token": 7, "value": map[string]any{"kind": "end"}}})
		case "textDocument/didChange":
			doc := msg["params"].(map[string]any)["textDocument"].(map[string]any)
			if strings.HasPrefix(mode, "pull-") {
				versions[doc["uri"].(string)] = doc["version"].(float64)
				continue
			}
			if strings.HasPrefix(mode, "publication-") {
				writeProtocolPublications(write, mode, doc)
				continue
			}
			for _, version := range []float64{doc["version"].(float64) - 1, doc["version"].(float64)} {
				write(map[string]any{"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": doc["uri"], "version": version, "diagnostics": []any{map[string]any{"range": map[string]any{"start": map[string]any{"line": 0, "character": 3}, "end": map[string]any{"line": 0, "character": 4}}, "message": "wire diagnostic"}}}})
			}
		}
	}
}

func writeProtocolPublications(write func(any), mode string, doc map[string]any) {
	// A known obsolete explicit version must never be mistaken for the new
	// source, including equal-text revisions and close/reopen.
	for i := range 2 {
		p := map[string]any{"uri": doc["uri"], "diagnostics": []any{
			map[string]any{"range": map[string]any{"start": map[string]any{"line": 0, "character": 3},
				"end": map[string]any{"line": 0, "character": 4}}, "message": "current input", "source": "test", "code": 42},
		}}
		if i == 0 {
			p["version"] = doc["version"].(float64) - 1
			p["diagnostics"].([]any)[0].(map[string]any)["message"] = "obsolete input"
		} else if mode == "publication-versioned" {
			p["version"] = doc["version"]
		}
		write(map[string]any{"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics", "params": p})
	}
}

func protocolIntegration(t *testing.T, mode, root string) *LSPIntegration {
	t.Helper()
	l := NewLSPIntegration(os.Args[0], []string{"-test.run=^TestProtocolServerHelper$"}, string(protocol.URIFromPath(root)), WithServerConfiguration(
		map[string]string{"CRUDE_PROTOCOL_HELPER": mode, "CRUDE_PROTOCOL_READY": filepath.Join(root, "ready")},
		map[string]any{"python": map[string]any{"analysis": map[string]any{"mode": "openFilesOnly"}}},
		map[string]any{"testOption": true},
	))
	t.Cleanup(func() {
		if err := l.Stop(); err != nil {
			t.Error(err)
		}
	})
	return l
}

func TestLSPProtocolConfigurationAndDuplicateOpen(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root with spaces")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	l := protocolIntegration(t, "normal", root)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := l.Start(ctx); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "test.py")
	diagnostics := make(chan []insight.LSPDiagnostic, 2)
	l.OnDiagnostics(func(p insight.DiagnosticPublication) {
		if p.Boundary.Source.Path == path {
			diagnostics <- p.Diagnostics
		}
	})
	openTestFile(t, l, ctx, path, "python", "a😀b")
	openTestFile(t, l, ctx, path, "python", "a😀b")
	openTestFile(t, l, ctx, path, "python", "a😀bc")
	definitions, err := l.RequestNavigation(ctx, path, insight.LSPNavigationDefinition, 0, 3, false)
	if err != nil || definitions.Kind != "definition" || definitions.WireVersion == 0 ||
		!bytes.Contains(definitions.JSON, []byte(`"targetSelectionRange"`)) ||
		!bytes.Contains(definitions.JSON, []byte(`"character":3`)) {
		t.Fatalf("original LocationLink result: %+v, %v", definitions, err)
	}
	completions, err := l.RequestCompletions(ctx, path, 0, 3, insight.LSPCompletionContext{})
	if err != nil || completions.WireVersion == 0 || completions.Unsupported ||
		!bytes.Contains(completions.JSON, []byte("${1|red,blue|};$0")) ||
		!bytes.Contains(completions.JSON, []byte("$TM_FILENAME")) {
		t.Fatalf("original completion response: %+v, %v", completions, err)
	}
	parsed, err := lspcompletion.Parse(completions.JSON)
	if err != nil || len(parsed.Items) != 2 {
		t.Fatalf("completion parse: %+v, %v", parsed, err)
	}
	var items []insight.CompletionItem
	for _, original := range parsed.Items {
		item, err := lspcompletion.Insertion(original)
		if err == nil {
			items = append(items, item)
		}
	}
	if len(items) != 1 || items[0].InsertText != "red;" || items[0].TextEdit == nil || items[0].TextEdit.Col != 3 || items[0].TextEdit.NewText != "red;" {
		t.Fatalf("completion edit/snippet: %+v", items)
	}
	if items[0].Snippet == nil || snippet.Validate("red;", items[0].Snippet) != nil {
		t.Fatalf("completion lost numeric plan: %+v", items[0])
	}
	symbols := l.RequestDocumentSymbols(ctx, path)
	if len(symbols) != 1 || symbols[0].Col != 3 {
		t.Fatalf("UTF16 symbols: %+v", symbols)
	}
	var trace []map[string]any
	// Two barriers allow the server-initiated configuration response to arrive
	// even when it races the first outgoing hover request.
	for range 2 {
		valueHover, err := l.RequestHover(ctx, path, 0, 3)
		value := valueHover.Text
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(value), &trace); err != nil {
			t.Fatal(err)
		}
	}
	opens, changes, configured, reply := 0, 0, false, false
	for _, msg := range trace {
		if cwd, ok := msg["cwd"]; ok && cwd != root {
			t.Fatalf("cwd = %v", cwd)
		}
		switch msg["method"] {
		case "initialize":
			p := msg["params"].(map[string]any)
			caps := p["capabilities"].(map[string]any)
			window, _ := caps["window"].(map[string]any)
			workspace := caps["workspace"].(map[string]any)
			if len(window) != 2 || window["workDoneProgress"] != true || workspace["applyEdit"] != true ||
				workspace["executeCommand"] == nil || workspace["workspaceEdit"] == nil ||
				workspace["didChangeConfiguration"].(map[string]any)["dynamicRegistration"] != true {
				t.Fatalf("unsupported capabilities: %v", caps)
			}
			// Dynamic registration is announced only where Crude keeps the
			// registrations: pull diagnostics.
			for name, feature := range caps["textDocument"].(map[string]any) {
				if feature.(map[string]any)["dynamicRegistration"] == true && name != "diagnostic" && name != "completion" {
					t.Fatalf("unsupported dynamic registration: %s", name)
				}
			}
			if diagnostic, _ := caps["textDocument"].(map[string]any)["diagnostic"].(map[string]any); diagnostic["dynamicRegistration"] != true ||
				workspace["diagnostics"].(map[string]any)["refreshSupport"] != true {
				t.Fatalf("pull diagnostics not announced: %v", caps)
			}
			if p["rootPath"] != root || p["rootUri"] != string(protocol.URIFromPath(root)) {
				t.Fatalf("root params: %v", p)
			}
			folders := p["workspaceFolders"].([]any)
			if len(folders) != 1 || folders[0].(map[string]any)["uri"] != p["rootUri"] {
				t.Fatalf("folders: %v", folders)
			}
			if p["initializationOptions"].(map[string]any)["testOption"] != true {
				t.Fatal("missing init options")
			}
		case "textDocument/didOpen":
			opens++
		case "textDocument/didChange":
			changes++
		case "workspace/didChangeConfiguration":
			configured = true
		case "workspace/didChangeWatchedFiles":
			t.Fatal("fake root-created notification")
		case "textDocument/hover":
			p := msg["params"].(map[string]any)["position"].(map[string]any)
			if p["character"] != float64(3) {
				t.Fatalf("rune-to-UTF16: %v", p)
			}
		}
		if msg["id"] == "configuration" && msg["method"] == nil {
			result := msg["result"].([]any)
			if result[0].(map[string]any)["mode"] != "openFilesOnly" || result[1] != nil || result[2].(map[string]any)["python"] == nil {
				t.Fatalf("configuration reply: %v", result)
			}
			reply = true
		}
	}
	if opens != 1 || changes != 1 || !configured || !reply {
		t.Fatalf("opens=%d changes=%d configured=%v reply=%v", opens, changes, configured, reply)
	}
	select {
	case ds := <-diagnostics:
		if len(ds) != 1 || ds[0].Col != 3 || ds[0].EndCol != 4 {
			t.Fatalf("wire diagnostics: %v", ds)
		}
	default:
		t.Fatal("current-version diagnostics missing")
	}
	select {
	case ds := <-diagnostics:
		t.Fatalf("stale diagnostics delivered: %v", ds)
	default:
	}
}

func TestLSPProtocolStopCancelsInitialize(t *testing.T) {
	root := t.TempDir()
	l := protocolIntegration(t, "cancel", root)
	started := make(chan error, 1)
	go func() { started <- l.Start(context.Background()) }()
	waitProtocolReady(t, root)
	if err := l.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-started:
		if err == nil {
			t.Fatal("cancelled Start succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("Stop failed to join Start")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.client != nil || l.launch != nil {
		t.Fatal("cancelled launch installed")
	}
}

func TestLSPProtocolCancelledStartDoesNotInstall(t *testing.T) {
	root := t.TempDir()
	l := protocolIntegration(t, "cancel", root)
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan error, 1)
	go func() { started <- l.Start(ctx) }()
	waitProtocolReady(t, root)
	cancel()
	select {
	case err := <-started:
		if err == nil {
			t.Fatal("cancelled Start succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("Start ignored cancellation")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.client != nil || l.launch != nil {
		t.Fatal("cancelled launch installed")
	}
}

func TestLSPDiagnosticsVersionsAndUTF16Columns(t *testing.T) {
	l := NewLSPIntegration("unused", nil, "")
	launch := &lspLaunch{}
	l.launch, l.client = launch, &lsp.Client{}
	path := filepath.Join(t.TempDir(), "test.go")
	l.openFiles[path] = &openFileState{text: "a😀bc", version: 3, boundary: testBoundary(path)}
	called := 0
	l.OnDiagnostics(func(p insight.DiagnosticPublication) {
		ds := p.Diagnostics
		called++
		if ds[0].Col != 3 || ds[0].EndCol != 4 {
			t.Fatalf("diagnostic columns = %v", ds)
		}

	})
	ds := []protocol.Diagnostic{{Range: protocol.Range{Start: protocol.Position{Character: 3}, End: protocol.Position{Character: 4}}}}
	v := int32(2)
	l.updateDiagnostics(launch, protocol.URIFromPath(path), &v, ds)
	v = 3
	l.updateDiagnostics(launch, protocol.URIFromPath(path), &v, ds)
	l.updateDiagnostics(&lspLaunch{}, protocol.URIFromPath(path), &v, ds)
	delete(l.openFiles, path)
	l.updateDiagnostics(launch, protocol.URIFromPath(path), nil, ds)
	reopened := testBoundary(path)
	reopened.Source.Lifetime = "open-2"
	l.openFiles[path] = &openFileState{text: "a😀bc", version: 4, boundary: reopened}
	l.updateDiagnostics(launch, protocol.URIFromPath(path), nil, ds)
	l.updateDiagnostics(launch, protocol.URIFromPath(path), &v, ds)
	if called != 2 {
		t.Fatalf("diagnostics callbacks = %d", called)
	}
}

func TestLSPVersionsAdvanceOnlyOnAdmittedWrites(t *testing.T) {
	l := protocolIntegration(t, "normal", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := l.Start(ctx); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "test.go")
	openTestFile(t, l, ctx, path, "go", "hello")
	openTestFile(t, l, ctx, path, "go", "hello")
	if l.versionCounter != 1 {
		t.Fatalf("duplicate open advanced version: %d", l.versionCounter)
	}
	if err := l.client.Kill(); err != nil {
		t.Fatal(err)
	}
	if version, err := l.UpdateFile(ctx, path, "changed", testBoundary(path)); err == nil || version != 0 {
		t.Fatalf("failed write = %d, %v", version, err)
	}
	// Exercise Notify's own failure too, as when the connection dies between
	// the availability check and the send. This is still the real dead client.
	l.mu.Lock()
	l.pipe = nil
	l.mu.Unlock()
	if version, err := l.UpdateFile(ctx, path, "changed", testBoundary(path)); err == nil || version != 0 ||
		!strings.Contains(err.Error(), "send didChange") {
		t.Fatalf("failed didChange = %d, %v", version, err)
	}
	other := filepath.Join(filepath.Dir(path), "other.go")
	if version, err := l.OpenFile(ctx, other, "go", "hello", testBoundary(other)); err == nil || version != 0 ||
		!strings.Contains(err.Error(), "send didOpen") {
		t.Fatalf("failed didOpen = %d, %v", version, err)
	}
	if l.versionCounter != 1 || l.openFiles[path].text != "hello" {
		t.Fatal("failed write admitted state")
	}
	if l.openFiles[other] != nil {
		t.Fatal("failed open installed document")
	}
}

func TestDeclaredReopenGetsFirstVersionedReport(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "header.h")
	l := protocolIntegration(t, "publication-on-reopen", root)
	l.reopenAfterSave = true
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := l.Start(ctx); err != nil {
		t.Fatal(err)
	}
	reports := make(chan insight.DiagnosticPublication, 4)
	l.OnDiagnostics(func(p insight.DiagnosticPublication) { reports <- p })
	boundary := testBoundary(path)
	first, err := l.OpenFile(ctx, path, "c", "char c;", boundary)
	if err != nil {
		t.Fatal(err)
	}
	if !l.RecheckByReopening(path, false) {
		t.Fatal("Refresh cannot request the first versioned report")
	}
	boundary.Context.Generation++
	now, err := l.ReopenDiagnosticView(ctx, path, "c", "char c;", boundary)
	if err != nil || now <= first {
		t.Fatalf("reopen = %d, %v; first version = %d", now, err, first)
	}
	select {
	case p := <-reports:
		if !p.Boundary.Equal(boundary) || p.ReportedVersion == nil || *p.ReportedVersion != now {
			t.Fatalf("the reopened view accepted an old or versionless reply: %+v", p)
		}
	case <-ctx.Done():
		t.Fatal("the reopened view did not receive a report")
	}
}

func TestSnippetPlainTextExpansion(t *testing.T) {
	for _, tc := range []struct {
		in, out string
		ok      bool
	}{
		{"color: ${1|red,blue|};$0", "color: red;", true},
		{"${1:hello} $1 ${2:${3:world}}", "hello hello world", true},
		{`\$ ${1:foo\}bar}`, "$ foo}bar", true},
		{"$TM_FILENAME", "", false},
		{"${1/foo/bar/}", "", false},
		{"${1:unterminated", "", false},
	} {
		got, plan, err := snippet.Parse(tc.in)
		ok := err == nil && plan != nil
		if got != tc.out || ok != tc.ok {
			t.Fatalf("expand %q = %q,%v; want %q,%v", tc.in, got, ok, tc.out, tc.ok)
		}
	}
}

func waitProtocolReady(t *testing.T, root string) {
	waitProtocolFile(t, filepath.Join(root, "ready"))
}

func waitProtocolFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("initialize notification deadlocked or server did not begin")
}

func TestLSPProtocolRequestCannotAttachAfterCloseReopen(t *testing.T) {
	root := t.TempDir()
	l := protocolIntegration(t, "stale", root)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := l.Start(ctx); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "test.go")
	openTestFile(t, l, ctx, path, "go", "a😀b")
	result := make(chan error, 1)
	go func() { _, err := l.RequestHover(ctx, path, 0, 3); result <- err }()
	waitProtocolFile(t, filepath.Join(root, "requested"))
	l.CloseFile(ctx, path)
	openTestFile(t, l, ctx, path, "go", "a😀b")
	if err := os.WriteFile(filepath.Join(root, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err == nil {
		t.Fatal("stale hover survived close/reopen")
	}
}

func TestLSPProtocolStdoutDeathWithoutWrites(t *testing.T) {
	root := t.TempDir()
	l := protocolIntegration(t, "stdout-death", root)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := l.Start(ctx); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "test.go")
	openTestFile(t, l, ctx, path, "go", "hello")
	_, _ = l.RequestHover(ctx, path, 0, 0)
	select {
	case <-l.Done():
	case <-time.After(time.Second):
		t.Fatal("stdout EOF not observed")
	}
	if err := l.Stop(); err != nil {
		t.Fatal(err)
	}
}
