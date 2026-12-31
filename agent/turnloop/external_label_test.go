package turnloop

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"crude/agent/tools"
)

func TestDescribeAgentCall(t *testing.T) {
	tests := []struct {
		name   string
		report ExternalToolCall
		kind   string
		label  string
		paths  []string
	}{
		{
			name:   "the title holds the raw input",
			report: ExternalToolCall{Kind: "read", Title: `read_files: {"files":[{"path":"C:\\work\\data.txt"},{"path":"b"}]}`, Input: json.RawMessage(`{"files":[{"path":"C:\\work\\data.txt"},{"path":"b"}]}`)},
			kind:   "read", label: `Reading C:\work\data.txt`, paths: []string{`C:\work\data.txt`, "b"},
		},
		{
			name:   "the title holds the start of the raw input",
			report: ExternalToolCall{Kind: "other", Title: `apply_patch: {"input":"*** Begin Patch\n*** Add File: made...`, Input: json.RawMessage(`{"input":"*** Begin Patch\n*** Add File: made.txt\n+done\n*** End Patch"}`)},
			kind:   "edit", label: "Editing made.txt", paths: []string{"made.txt"},
		},
		{
			name:   "the title starts with the name of the tool",
			report: ExternalToolCall{Kind: "other", Name: "shell", Title: "shell · cat data.txt", Input: json.RawMessage(`{"command":"cat data.txt"}`)},
			kind:   "execute", label: "Running cat data.txt",
		},
		{
			name:   "the title says what the kind says",
			report: ExternalToolCall{Kind: "execute", Title: "Running: make", Input: json.RawMessage(`{"command":"make"}`)},
			kind:   "execute", label: "Running make",
		},
		{
			name:   "the place of a command is its folder",
			report: ExternalToolCall{Kind: "execute", Title: "bash", Input: json.RawMessage(`{"command":"make"}`), Paths: []string{"/work"}},
			kind:   "execute", label: "Running make",
		},
		{
			name:   "the command calls a shell for a script",
			report: ExternalToolCall{Kind: "execute", Title: "ls -la", Input: json.RawMessage(`{"command":"\"C:\\\\Program Files\\\\PowerShell\\\\7\\\\pwsh.exe\" -Command 'ls -la'"}`)},
			kind:   "execute", label: "Running ls -la",
		},
		{
			name:   "only the name of the tool",
			report: ExternalToolCall{Kind: "search", Title: "Grep", Input: json.RawMessage(`{"pattern":"func main"}`)},
			kind:   "search", label: "Searching func main",
		},
		{
			name:   "a tool of a tool server keeps its kind",
			report: ExternalToolCall{Kind: "other", Name: "mcp__github__create_issue", Title: `{"title":"Bug"}`, Input: json.RawMessage(`{"title":"Bug"}`)},
			kind:   "other", label: "Using a tool mcp__github__create_issue",
		},
		{
			name:   "only the name of the tool, and nothing that it works on",
			report: ExternalToolCall{Kind: "read", Title: "ReadFile"},
			kind:   "read", label: "Reading",
		},
		{
			name:   "a file with the name of a tool",
			report: ExternalToolCall{Kind: "read", Title: "README"},
			kind:   "read", label: "Reading README",
		},
		{
			name:   "a title that says what the agent does",
			report: ExternalToolCall{Kind: "edit", Title: "Preparing file…"},
			kind:   "edit", label: "Preparing file…",
		},
		{
			name:   "words with a bracket stay",
			report: ExternalToolCall{Kind: "think", Title: "Compare a[0] and {x}"},
			kind:   "think", label: "Thinking Compare a[0] and {x}",
		},
		{
			name:   "a title for people stays",
			report: ExternalToolCall{Kind: "fetch", Title: "Fetching https://example.com", Input: json.RawMessage(`{"url":"https://example.com"}`)},
			kind:   "fetch", label: "Fetching https://example.com",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			call := describeAgentCall(test.report)
			name := ExternalToolName(call.kind)
			label, _ := tools.ExternalToolLabel(name, tools.SummarizeArgs(name, externalToolArguments(call, test.report.Input)))
			if call.kind != test.kind || label != test.label || !reflect.DeepEqual(call.paths, test.paths) {
				t.Fatalf("kind %q, label %q, paths %q", call.kind, label, call.paths)
			}
		})
	}
}

func TestNamesCrudeTool(t *testing.T) {
	tests := []struct {
		name   string
		report ExternalToolCall
		want   bool
	}{
		{"title", ExternalToolCall{Kind: "other", Title: "mcp__crude__read_file"}, true},
		{"own name", ExternalToolCall{Kind: "other", Name: "mcp__crude__read_file", Title: `{"path":"a"}`}, true},
		{"title with arguments", ExternalToolCall{Kind: "other", Title: `crude__read_file: {"path":"C:\\a\\notes...`}, true},
		{"command with arguments", ExternalToolCall{Kind: "execute", Title: `crude read_file: {"path":"a"}`}, false},
		{"command kind with the server in the input", ExternalToolCall{Kind: "execute", Title: "crude: read_file", Input: json.RawMessage(`{"server":"crude","tool":"read_file","arguments":{}}`)}, true},
		{"a command with the same words", ExternalToolCall{Kind: "execute", Title: "crude read_file", Input: json.RawMessage(`{"command":"crude read_file"}`)}, false},
		{"a command of the tool, not of the program", ExternalToolCall{Kind: "execute", Title: "crude-read_file", Input: json.RawMessage(`{"command":"sleep 60"}`)}, true},
		{"a command that starts with the same words", ExternalToolCall{Kind: "execute", Title: "crude read_file", Input: json.RawMessage(`{"command":"crude read_file && rm -rf ."}`)}, false},
		{"another server", ExternalToolCall{Kind: "other", Name: "mcp__other__read_file"}, false},
	}
	for _, test := range tests {
		if got := namesCrudeTool(test.report, "read_file"); got != test.want {
			t.Errorf("%s: %v", test.name, got)
		}
	}
}

func TestAgentFilesHaveTheNamesOfTheProject(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "other.txt")
	turn := &ExternalTurn{Agent: &Agent{WorkDir: root}}
	got := turn.projectPaths([]string{filepath.Join(root, "src", "main.go"), filepath.ToSlash(filepath.Join(root, "a.txt")), "b.txt", outside, root})
	want := []string{filepath.Join("src", "main.go"), "a.txt", "b.txt", outside, root}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paths %q, want %q", got, want)
	}
}

func TestFilePermissionQuestionsNameOneChange(t *testing.T) {
	for _, tc := range []struct{ op, verb string }{{"Create", "create"}, {"Update", "change"}, {"Delete", "delete"}, {"Move", "move"}, {"Rename", "rename"}} {
		if got, want := fileQuestion("Mira", tc.op, "notes.txt"), "Let Mira "+tc.verb+" notes.txt?"; got != want {
			t.Errorf("%s: %q, want %q", tc.op, got, want)
		}
	}
	turn := &ExternalTurn{}
	var action externalAction
	turn.fileAction(&action, "delete", nil, []string{"notes.txt"})
	if action.question != "Let the agent delete notes.txt?" || action.target != "notes.txt" {
		t.Fatalf("external deletion: %q about %q", action.question, action.target)
	}
}
