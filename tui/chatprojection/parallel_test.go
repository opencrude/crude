package chatprojection

import (
	"encoding/json"
	"strings"
	"testing"

	"crude/types/conversation"
)

func TestParallelCommandReadsAndWrites(t *testing.T) {
	input := `{"tool_uses":[{"recipient_name":"functions.write_stdin","parameters":{"session_id":37,"chars":""}},{"recipient_name":"functions.write_stdin","parameters":{"session_id":41,"chars":"private text\n"}}]}`
	body := `{"results":[{"recipient_name":"write_stdin","result":"{\"output\":\"first line\",\"exit_code\":0}"},{"recipient_name":"write_stdin","result":"{\"output\":\"ok\",\"exit_code\":0}"}]}`
	for _, width := range []int{38, 160} {
		r := newActivityRenderer()
		r.SyncMessages([]conversation.ChatMessage{{InternalID: "batch", Role: "tool", ToolName: "multi_tool_use.parallel", ToolInput: input, Content: body, ToolStatus: "success", ToolPreviewPhase: "done"}}, 1, 0)
		rows, _, _ := r.ExportMessageRows(width)
		if len(rows) != 1 {
			t.Fatalf("missing group at %d", width)
		}
		if width == 160 {
			text := strings.Join(rows[0].Lines, "\n")
			if !strings.Contains(text, "Sent input") || !strings.Contains(text, "Read command output") {
				t.Errorf("group confused input with output: %s", text)
			}
		}
		r.ToggleDisclosure(rows[0].ID)
		r.ToggleDisclosure("batch:0")
		rows, _, _ = r.ExportMessageRows(width)
		text := strings.Join(rows[0].Lines, "\n")
		if !strings.Contains(text, "Read output from command 37") || !strings.Contains(text, "Sent input to command 41") ||
			!strings.Contains(text, "first line") || strings.Contains(text, "private text") || strings.Contains(text, "chars") {
			t.Errorf("wrong command leaves at %d: %s", width, text)
		}
	}
}

func TestParallelUsesSameTreeAsIndividualTools(t *testing.T) {
	input := `{"tool_uses":[{"recipient_name":"functions.execute_command","parameters":{"command":"git status --short"}},{"recipient_name":"functions.read_file","parameters":{"path":"a.go"}}]}`
	body := `{"results":[{"recipient_name":"execute_command","result":"first line\nlast line","error":false},{"recipient_name":"read_file","result":"package main","error":false}]}`
	r := newActivityRenderer()
	r.SyncMessages([]conversation.ChatMessage{{InternalID: "batch", Role: "tool", ToolName: "multi_tool_use.parallel", ToolInput: input, Content: body, ToolStatus: "success", ToolPreviewPhase: "done"}}, 1, 0)
	rows, _, _ := r.ExportMessageRows(100)
	if len(rows) != 1 || rows[0].ID != "activity:batch:0" {
		t.Fatalf("batch bypasses activity tree: %+v", rows)
	}
	r.ToggleDisclosure(rows[0].ID)
	rows, _, _ = r.ExportMessageRows(100)
	text := strings.Join(rows[0].Lines, "\n")
	if !strings.Contains(text, "git status --short") || !strings.Contains(text, "Read a.go") || strings.Contains(text, `{"results"`) {
		t.Fatalf("batch operands lost: %s", text)
	}
	r.ToggleDisclosure("batch:0")
	rows, _, _ = r.ExportMessageRows(100)
	text = strings.Join(rows[0].Lines, "\n")
	if !strings.Contains(text, "first line") || !strings.Contains(text, "last line") || strings.Contains(text, `\n`) {
		t.Fatalf("child output not decoded: %s", text)
	}
}

func TestParallelAgentHandlesStaySemanticThroughPreviewAndResult(t *testing.T) {
	r := newActivityRenderer()
	input := `{"tool_uses":[{"recipient_name":"agent_wait","parameters":{"agent_id":"agent-8f21"}},{"recipient_name":"agent_control","parameters":{"agent_id":"agent-39bf","operation":"cancel"}}]}`
	message := conversation.ChatMessage{InternalID: "batch", Role: conversation.RoleTool, ToolName: "multi_tool_use.parallel",
		ToolInput: input, ToolStatus: conversation.ToolStatusStreaming, ToolPreviewPhase: conversation.ToolPreviewPreparing}
	settled, err := json.Marshal(map[string]any{"results": []map[string]any{
		{"recipient_name": "agent_wait", "result": `{"id":"agent-8f21","name":"Lily","category":"researcher","state":"available","presence":"attached","runtime_epoch":1}`},
		{"recipient_name": "agent_control", "result": "control requested"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for i, body := range []string{"", `{"results":[{"recipient_name":"agent_wait","phase":"running"},null]}`,
		string(settled)} {
		message.Content = body
		if i == 2 {
			message.ToolStatus, message.ToolPreviewPhase = conversation.ToolStatusSuccess, conversation.ToolPreviewDone
		}
		r.SyncMessages([]conversation.ChatMessage{message}, uint64(i+1), 0)
		rows, _, _ := r.ExportMessageRows(100)
		if len(rows) != 2 {
			t.Fatalf("preview %d: child rows=%+v", i, rows)
		}
		for j, want := range []string{"agent-8f21", "agent-39bf"} {
			text := strings.Join(rows[j].Lines, "\n")
			if !strings.Contains(text, want) || strings.Contains(text, `"agent_id"`) || strings.Contains(text, "{\\") {
				t.Fatalf("preview %d child %d leaked arguments: %q", i, j, text)
			}
		}
	}
}

func TestParallelMutationAndFailureAreIndependent(t *testing.T) {
	r := newActivityRenderer()
	r.SyncMessages([]conversation.ChatMessage{{InternalID: "batch", Role: "tool", ToolName: "multi_tool_use.parallel", ToolInput: `{"tool_uses":[{"recipient_name":"read_file","parameters":{"path":"a.go"}},{"recipient_name":"write_file","parameters":{"path":"b.go"}},{"recipient_name":"exec_command","parameters":{"cmd":"go test ./..."}}]}`, Content: `{"results":[{"recipient_name":"read_file","result":"ok","error":false},{"recipient_name":"write_file","result":"Written 1 line\n+new content","error":false},{"recipient_name":"exec_command","result":"{\"exit_code\":1,\"output\":\"FAIL\\ndetail\"}","error":true}]}`, ToolStatus: "error", ToolPreviewPhase: "error"}}, 1, 0)
	rows, _, _ := r.ExportMessageRows(100)
	if len(rows) != 3 || rows[1].ID != "batch:1" || r.disclosureState(r.activityMessages["batch:1"]) != DisclosureExpanded {
		t.Fatalf("mutation buried in batch: %+v", rows)
	}
	text := strings.Join(rows[2].Lines, "\n")
	if !strings.Contains(text, "exit 1") || strings.Contains(text, "detail") {
		t.Fatalf("compact failed child lost status or exposed output: %s", text)
	}
	if !strings.Contains(strings.Join(rows[1].Lines, "\n"), "new content") {
		t.Fatal("default mutation view lost its full evidence")
	}
	r.ToggleDisclosure("batch:1")
	rows, _, _ = r.ExportMessageRows(100)
	if strings.Contains(strings.Join(rows[1].Lines, "\n"), "new content") {
		t.Fatal("mutation cannot be collapsed")
	}
	r.ToggleDisclosure("batch:2")
	rows, _, _ = r.ExportMessageRows(100)
	text = strings.Join(rows[2].Lines, "\n")
	if !strings.Contains(text, "exit 1") || !strings.Contains(text, "detail") || strings.Contains(text, `\n`) {
		t.Fatalf("failure lost readable output: %s", text)
	}
}

func TestParallelCancellationStopsIncompleteChild(t *testing.T) {
	msg := conversation.ChatMessage{InternalID: "batch", Role: "tool", ToolName: "multi_tool_use.parallel", ToolInput: `{"tool_uses":[{"recipient_name":"read_file","parameters":{"path":"a.go"}}]}`, Content: `{"results":[{"recipient_name":"read_file","phase":"running"}]}`, ToolStatus: conversation.ToolStatusCancelled}
	children := parallelMessages(&msg)
	if len(children) != 1 || children[0].ToolStatus != conversation.ToolStatusCancelled || activityRunning(children[0]) || toolRowFrameSensitive(*children[0]) {
		t.Fatalf("stopped batch left an animated child: %+v", children)
	}
	r := newActivityRenderer()
	r.SyncMessages([]conversation.ChatMessage{msg}, 1, 0)
	rows, _, _ := r.ExportMessageRows(100)
	if len(rows) != 1 || !strings.Contains(strings.Join(rows[0].Lines, "\n"), "Stopped read file a.go") {
		t.Fatalf("stopped child painted as success: %+v", rows)
	}
}

func TestParallelUnresolvedChildrenDoNotSplitOrRenumberKnownLeaves(t *testing.T) {
	r := newActivityRenderer()
	msg := conversation.ChatMessage{InternalID: "batch", ToolID: "call", Role: conversation.RoleTool,
		ToolName: "multi_tool_use.parallel", ToolStatus: conversation.ToolStatusStreaming,
		ToolInput: `{"tool_uses":[{}, {"recipient_name":"functions.read_file","parameters":{"path":"a.go"}}, {"parameters":{"path":"b.go"}}]}`}
	r.SyncMessages([]conversation.ChatMessage{msg}, 1, 0)
	rows, _, _ := r.ExportMessageRows(100)
	if len(rows) != 1 || rows[0].ID != "activity:batch:1" || !strings.Contains(strings.Join(rows[0].Lines, "\n"), "a.go") {
		t.Fatalf("unresolved siblings changed placement or source indices: %+v", rows)
	}
	if r.activityMessages["batch:0"] != nil || r.activityMessages["batch:2"] != nil {
		t.Fatal("unresolved siblings became display nodes")
	}
	msg.ToolInput = `{"tool_uses":[{}, {"recipient_name":"functions.read_file","parameters":{"path":"a.go"}}, {"recipient_name":"write_file","parameters":{"path":"b.go","content":"line one\nline two"}}, {"recipient_name":"read_file_extra","parameters":{}}]}`
	r.SyncMessages([]conversation.ChatMessage{msg}, 2, 0)
	rows, _, _ = r.ExportMessageRows(100)
	if len(rows) != 3 || rows[0].ID != "activity:batch:1" || rows[1].ID != "batch:2" || rows[2].ID != "batch:3" {
		t.Fatalf("mutation/unknown tool did not start in its standalone slot: %+v", rows)
	}
	if !strings.Contains(strings.Join(rows[1].Lines, "\n"), "b.go") || r.disclosureState(r.activityMessages["batch:2"]) != DisclosureExpanded {
		t.Fatal("preparation gating suppressed the mutation preview or changed its disclosure")
	}
}

func TestParallelEmptyEnvelopeHidesOnlyLivePreparation(t *testing.T) {
	for _, tc := range []struct {
		status, phase, content, want string
	}{
		{conversation.ToolStatusStreaming, conversation.ToolPreviewPreparing, "", ""},
		{conversation.ToolStatusStreaming, conversation.ToolPreviewStreaming, "", ""},
		{conversation.ToolStatusError, conversation.ToolPreviewError, "Error: malformed tool call", "malformed tool call"},
		{conversation.ToolStatusCancelled, conversation.ToolPreviewDone, "", "Stopped"},
		{"interrupted", conversation.ToolPreviewDone, "", "Not run"},
	} {
		t.Run(tc.status+"/"+tc.phase, func(t *testing.T) {
			r := newActivityRenderer()
			r.SyncMessages([]conversation.ChatMessage{{InternalID: "batch", Role: conversation.RoleTool,
				ToolName: "multi_tool_use.parallel", ToolStatus: tc.status, ToolPreviewPhase: tc.phase,
				ToolInput: `{"tool_uses":[{}]}`, Content: tc.content}}, 1, 0)
			rows, _, _ := r.ExportMessageRows(100)
			if tc.want == "" {
				if len(rows) != 0 {
					t.Fatalf("empty preparation became a transcript row: %+v", rows)
				}
			} else if len(rows) != 1 || !strings.Contains(strings.Join(rows[0].Lines, "\n"), tc.want) {
				t.Fatalf("settled outcome disappeared with the empty preview: %+v", rows)
			}
		})
	}
}

func TestParallelAgentWaitFailureUsesTypedRunOutcome(t *testing.T) {
	input := `{"tool_uses":[{"recipient_name":"agent_wait","parameters":{"run_id":"run-failed"}}]}`
	result := `{"id":"run-failed","agent_id":"agent-1","state":"failed","version":3,"outcome":"provider failed"}`
	body, err := json.Marshal(map[string]any{"results": []map[string]any{{"recipient_name": "agent_wait", "result": result, "error": false}}})
	if err != nil {
		t.Fatal(err)
	}
	r := newActivityRenderer()
	r.SyncMessages([]conversation.ChatMessage{{InternalID: "batch", Role: "tool", ToolName: "multi_tool_use.parallel", ToolInput: input, Content: string(body), ToolStatus: "success", ToolPreviewPhase: "done"}}, 1, 0)
	rows, _, _ := r.ExportMessageRows(100)
	if len(rows) != 1 {
		t.Fatalf("parallel child rows: %+v", rows)
	}
	text := strings.Join(rows[0].Lines, "\n")
	if !strings.Contains(text, "Agent run failed run-failed") || !strings.Contains(text, "Run failed") || strings.Contains(text, `"state"`) {
		t.Fatalf("parallel run outcome rendered incorrectly: %q", text)
	}
	if eligible, _ := activityOutcome(r.activityMessages["batch:0"]); !strings.Contains(text, "× ") || eligible {
		t.Fatalf("parallel run failure was grouped as successful work: %q", text)
	}
}
