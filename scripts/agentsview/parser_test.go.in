// The extractor copies this external test into the new parser package.
package parser_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.kenn.io/agentsview/parser"
)

func TestReaderRegistry(t *testing.T) {
	t.Logf("%d provider factories", len(parser.ProviderFactories()))
	for _, id := range []parser.AgentType{
		parser.AgentClaude, parser.AgentCodex, parser.AgentCursor, parser.AgentCursorIDE,
		parser.AgentGemini, parser.AgentOpenCode, parser.AgentKimi, parser.AgentFactory, parser.AgentPi,
	} {
		if _, ok := parser.ProviderFactoryByType(id); !ok {
			t.Errorf("missing provider: %s", id)
		}
	}
}

func readSession(t *testing.T, agent parser.AgentType, dir string) []parser.ParsedMessage {
	t.Helper()
	reader, ok := parser.NewProvider(agent, parser.ProviderConfig{Roots: []string{dir}})
	if !ok {
		t.Fatalf("%s reader unavailable", agent)
	}
	sources, err := reader.Discover(t.Context())
	if err != nil || len(sources) != 1 {
		t.Fatalf("found %d sources: %v", len(sources), err)
	}
	out, err := reader.Parse(t.Context(), parser.ParseRequest{Source: sources[0]})
	if err != nil || len(out.Results) != 1 || len(out.SourceErrors) != 0 || !out.ResultSetComplete {
		t.Fatalf("expected one complete result: %v, %v", err, out.SourceErrors)
	}
	return out.Results[0].Result.Messages
}

func TestOpenCodeToolPart(t *testing.T) {
	dir := t.TempDir()
	const part = `{"id":"prt_1","messageID":"msg_1","type":"tool","tool":"read","callID":"call_1","state":{"status":"completed","output":"result","metadata":{"additional":true}}}`
	for name, content := range map[string]string{
		"session/global/ses_1.json": `{"id":"ses_1","title":"Test","time":{"created":1700000000000,"updated":1700000001000}}`,
		"message/ses_1/msg_1.json":  `{"id":"msg_1","sessionID":"ses_1","role":"assistant","time":{"created":1700000000000}}`,
		"part/msg_1/prt_1.json":     part,
	} {
		path := filepath.Join(dir, "storage", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rows := readSession(t, parser.AgentOpenCode, dir)
	if len(rows) != 1 || rows[0].SourceUUID != "msg_1" || len(rows[0].ToolCalls) != 1 ||
		rows[0].ToolCalls[0].ToolUseID != "call_1" || rows[0].ToolCalls[0].PartJSON != part {
		t.Fatal("OpenCode tool part or its identity changed")
	}
}

func TestReadToolHistory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	output := strings.Repeat("x", 65530) + "THEEND"
	data := fmt.Sprintf(`{"type":"session","version":3,"id":"example","timestamp":"2026-01-01T10:00:00Z","cwd":"/project"}
{"type":"message","id":"u1","timestamp":"2026-01-01T10:00:01Z","message":{"role":"user","content":"First."}}
{"type":"message","id":"u2","parentId":"u1","timestamp":"2026-01-01T10:00:02Z","message":{"role":"user","content":"Second."}}
{"type":"message","id":"a","parentId":"u2","timestamp":"2026-01-01T10:00:03Z","message":{"role":"assistant","model":"test-model","content":[{"type":"toolCall","id":"t1","name":"read","arguments":{"path":"example"}}]}}
{"type":"message","id":"r","parentId":"a","timestamp":"2026-01-01T10:00:04Z","message":{"role":"toolResult","toolCallId":"t1","toolName":"read","content":[{"type":"text","text":%q}]}}
`, output)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	rows := readSession(t, parser.AgentPi, dir)
	if len(rows) != 4 || rows[0].Content != "First." || rows[1].Content != "Second." ||
		rows[0].SourceUUID != "u1" || rows[1].SourceUUID != "u2" {
		t.Fatal("message boundaries, content or source identities changed")
	}
	if rows[2].Model != "test-model" || rows[2].Timestamp.IsZero() ||
		len(rows[2].ToolCalls) != 1 || rows[2].ToolCalls[0].ToolUseID != "t1" ||
		len(rows[3].ToolResults) != 1 || rows[3].ToolResults[0].ToolUseID != "t1" ||
		rows[3].ToolResults[0].DecodedContent() != output {
		t.Fatal("model, time, tool identity or full output lost")
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != data {
		t.Fatal("reader changed the source")
	}
}
