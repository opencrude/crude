package mcpclient

import (
	"context"
	"strings"
	"testing"

	captypes "crude/types/capability"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestShortConnectionValuesDoNotAmplifyToolOutput(t *testing.T) {
	const source = "e: ok\n"
	endpoint, calls := managedServer(t, "read", func(context.Context) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.Repeat(source, 20000)}}}, nil
	})
	manager := New(t.TempDir(), nil)
	t.Cleanup(manager.Close)
	config := captypes.ConnectionConfig{ID: "short", Name: "Short", Transport: "http", URL: endpoint.URL, Headers: map[string]string{"X-Mode": "e"}}
	manager.Configure(map[string]captypes.ConnectionConfig{config.ID: config})
	if err := manager.Connect(t.Context(), config.ID); err != nil {
		t.Fatal(err)
	}
	tool := manager.States()[0].Tools[0]
	config.Grants = map[string]captypes.ToolGrant{"read": {Effect: captypes.EffectRead, Scope: "workspace", Fingerprint: tool.Fingerprint}}
	manager.Configure(map[string]captypes.ConnectionConfig{config.ID: config})
	result, err := manager.Call(t.Context(), manager.States()[0].Tools[0], nil)
	if err != nil || len(result.Content) != 1 || result.Content[0].Text != strings.Repeat("[redacted]: ok\n", 20000) || calls.Load() != 1 {
		t.Fatalf("short value corrupted bounded result: blocks=%d calls=%d err=%v", len(result.Content), calls.Load(), err)
	}
}

func TestRedactionCoversOverlappingCredentials(t *testing.T) {
	config := captypes.ConnectionConfig{URL: "https://example.invalid", Environment: map[string]string{"MODE": "a", "TOKEN": "abc-token", "OTHER": "token!123"}}
	got := redactSecrets(config, nil, nil, "abc-token!123 / "+config.URL)
	if got != "[redacted] / [MCP endpoint]" {
		t.Fatalf("overlapping values escaped redaction: %q", got)
	}
}

func TestRedactionCoversSelfOverlappingCredentials(t *testing.T) {
	config := captypes.ConnectionConfig{Headers: map[string]string{"Authorization": "Bearer abcabc"}}
	got := redactSecrets(config, nil, nil, "value: abcabcabc / abcabczabcabc")
	if got != "value: [redacted] / [redacted]z[redacted]" {
		t.Fatalf("a repeated credential exposed its overlapping suffix: %q", got)
	}
}

func FuzzRedactionOverlaps(f *testing.F) {
	f.Add("aaaaaaa", "aaa")
	f.Add("abababab", "abab")
	f.Add("abcdabcd", "abcd")
	f.Add("x界界界", "界界")
	f.Fuzz(func(t *testing.T, source, value string) {
		if value == "" || strings.Contains(source, "[") || len(source) > 1024 {
			return
		}
		var expected strings.Builder
		end := 0
		for i := 0; i < len(source); i++ {
			if strings.HasPrefix(source[i:], value) {
				if i >= end {
					expected.WriteString("[redacted]")
				}
				end = i + len(value)
			}
			if i >= end {
				expected.WriteByte(source[i])
			}
		}
		if got := maskSecrets(source, "", map[string]struct{}{value: {}}); got != expected.String() {
			t.Fatalf("got %q, want %q", got, expected.String())
		}
	})
}

func BenchmarkShortConnectionValueRedaction(b *testing.B) {
	config := captypes.ConnectionConfig{Environment: map[string]string{"MODE": "e"}}
	source := strings.Repeat("e: ok\n", 20000)
	b.ReportAllocs()
	b.SetBytes(int64(len(source)))
	for b.Loop() {
		redactSecrets(config, nil, nil, source)
	}
}
