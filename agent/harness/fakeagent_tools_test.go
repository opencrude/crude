package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// setUp keeps what Crude gave a session when it opened.
func (f *fakeAgent) setUp(session acp.SessionId, servers []acp.McpServer, system *acp.SystemPrompt) {
	f.mu.Lock()
	f.servers[session] = servers
	if fakeOffers("one-server") {
		// As some agents do: the newest tool server serves every session.
		for id := range f.servers {
			f.servers[id] = servers
		}
	}
	f.mu.Unlock()
	kinds := []string{}
	for _, server := range servers {
		switch {
		case server.Http != nil:
			kinds = append(kinds, "http:"+server.Http.Name)
		case server.Stdio != nil:
			kinds = append(kinds, "stdio:"+server.Stdio.Name)
		}
	}
	text := ""
	if system != nil {
		text = string(system.Mode) + "\n" + promptText(system.Content)
	}
	f.log(fakeLogEntry{Method: "setup", Session: string(session), Text: text, Value: strings.Join(kinds, ",")})
	if fakeOffers("commands") {
		// As real agents do: the commands come soon after the session opens.
		time.AfterFunc(100*time.Millisecond, func() {
			f.update(context.Background(), session, acp.SessionUpdate{AvailableCommandsUpdate: &acp.SessionAvailableCommandsUpdate{AvailableCommands: fakeCommands()}})
		})
	}
}

func (f *fakeAgent) setRunning(running bool) {
	f.mu.Lock()
	f.running = running
	f.mu.Unlock()
}

// HandleExtensionMethod takes input for the turn that runs.
func (f *fakeAgent) HandleExtensionMethod(_ context.Context, method string, params json.RawMessage) (any, error) {
	if method != steeringMethod || !fakeOffers("steer") {
		return nil, acp.NewMethodNotFound(method)
	}
	var request struct {
		Prompt []acp.ContentBlock `json:"prompt"`
	}
	if err := json.Unmarshal(params, &request); err != nil {
		return nil, acp.NewInvalidParams(nil)
	}
	f.mu.Lock()
	running := f.running
	f.mu.Unlock()
	text := promptText(request.Prompt)
	f.log(fakeLogEntry{Method: "steer", Text: text})
	if !running {
		return map[string]string{"outcome": "promptRequired", "reason": "noRunningTurn"}, nil
	}
	f.steering <- text
	return map[string]string{"outcome": "injected"}, nil
}

// connect opens the tool server that Crude gave the session, as an agent
// program does.
func (f *fakeAgent) connect(ctx context.Context, session acp.SessionId) (*mcp.ClientSession, error) {
	f.mu.Lock()
	servers := f.servers[session]
	f.mu.Unlock()
	if len(servers) != 1 {
		return nil, fmt.Errorf("%d tool servers", len(servers))
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "fake", Version: "1"}, nil)
	if server := servers[0].Http; server != nil {
		return client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.Url}, nil)
	}
	server := servers[0].Stdio
	command := exec.Command(server.Command, server.Args...)
	command.Env = os.Environ()
	for _, variable := range server.Env {
		command.Env = append(command.Env, variable.Name+"="+variable.Value)
	}
	return client.Connect(ctx, &mcp.CommandTransport{Command: command}, nil)
}

// toolScenario uses Crude's tools. The words of the prompt choose the form:
// "with-id" sends the agent's own call id, "report-late" announces the call
// after it ran, "impatient" stops waiting before the tool ends, and
// "abandons" ends its prompt while the call still runs.
func (f *fakeAgent) toolScenario(ctx context.Context, session acp.SessionId, text string) (acp.PromptResponse, error) {
	end := func(answer string) (acp.PromptResponse, error) {
		f.update(ctx, session, acp.UpdateAgentMessageText(answer))
		return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
	}
	server, err := f.connect(ctx, session)
	if err != nil {
		return end("No tools: " + err.Error())
	}
	abandons := strings.Contains(text, "abandons")
	if !abandons {
		defer server.Close()
	}
	listed, err := server.ListTools(ctx, nil)
	if err != nil {
		return end("No list: " + err.Error())
	}
	names := []string{}
	for _, tool := range listed.Tools {
		names = append(names, tool.Name)
	}
	f.log(fakeLogEntry{Method: "tools", Value: strings.Join(names, ",")})

	arguments := map[string]any{"command": "echo hello"}
	id, title := acp.ToolCallId("crude-call-1"), "mcp__crude__execute_command"
	if strings.Contains(text, "id-names-tool") {
		// Only the id says that the call is for a tool of Crude.
		id, title = "mcp_crude_execute_command__call_1", "execute_command(command: echo hello)"
	}
	if value := absolutePath(text); value != "" {
		arguments["command"] = "echo " + value
	}
	name := "execute_command"
	if strings.Contains(text, "to-answer") {
		name, title, arguments = "reply", "mcp__crude__reply", map[string]any{"content": "Yes, both are."}
	}
	announce := func() {
		f.update(ctx, session, acp.StartToolCall(id, title,
			acp.WithStartKind(acp.ToolKindOther), acp.WithStartStatus(acp.ToolCallStatusPending), acp.WithStartRawInput(arguments)))
	}
	params := &mcp.CallToolParams{Name: name, Arguments: arguments}
	if strings.Contains(text, "with-id") {
		params.Meta = mcp.Meta{"fake/toolUseId": "crude-call-1"}
	}
	if strings.Contains(text, "with-session") {
		params.Meta = mcp.Meta{"fake/session": string(session)}
	}
	if !strings.Contains(text, "report-late") {
		announce()
		f.logPermission(f.ask(ctx, session, id, acp.ToolKindOther, allowOnceOptions))
	}
	if abandons {
		// The agent ends its prompt and leaves the request open, so Crude
		// sees the end of the prompt before any sign that it stopped waiting.
		go func() {
			defer server.Close()
			_, _ = server.CallTool(context.WithoutCancel(ctx), params)
		}()
		time.Sleep(100 * time.Millisecond)
		return end("Moved on.")
	}
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if strings.Contains(text, "impatient") {
		time.AfterFunc(200*time.Millisecond, cancel)
	}
	result, err := server.CallTool(callCtx, params)
	if strings.Contains(text, "report-late") {
		announce()
	}
	status, answer := acp.ToolCallStatusCompleted, ""
	if err != nil {
		status, answer = acp.ToolCallStatusFailed, "error: "+err.Error()
	} else {
		for _, content := range result.Content {
			if content, ok := content.(*mcp.TextContent); ok {
				answer += content.Text + "\n"
			}
		}
	}
	f.log(fakeLogEntry{Method: "tool-result", Text: answer, Value: fmt.Sprint(result != nil && result.IsError)})
	f.update(ctx, session, acp.UpdateToolCall(id, acp.WithUpdateStatus(status),
		acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("the agent's copy of the result"))})))
	return end("Used Crude.")
}

// workScenario runs one tool of its own and goes on, until input arrives or
// Crude stops it.
func (f *fakeAgent) workScenario(ctx context.Context, session acp.SessionId, text string) (acp.PromptResponse, error) {
	f.update(ctx, session, withMessageID(acp.UpdateAgentMessageText("Working."), "m1"))
	steps := 100
	if strings.Contains(text, "for a second") {
		steps = 12
	}
	for step := 1; step <= steps; step++ {
		id := acp.ToolCallId(fmt.Sprintf("work-%d", step))
		f.update(ctx, session, acp.StartToolCall(id, "Work", acp.WithStartKind(acp.ToolKindRead), acp.WithStartStatus(acp.ToolCallStatusInProgress)))
		time.Sleep(50 * time.Millisecond)
		f.update(ctx, session, acp.UpdateToolCall(id, acp.WithUpdateStatus(acp.ToolCallStatusCompleted)))
		select {
		case text := <-f.steering:
			f.update(ctx, session, withMessageID(acp.UpdateAgentMessageText("Heard "+strings.TrimSpace(lastLine(text))+"."), "m2"))
			return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
		case <-ctx.Done():
			return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
		case <-time.After(20 * time.Millisecond):
		}
	}
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

// shellScenario runs commands in the agent's own shell, as Codex and Claude Code
// do: the output comes in the metadata of the call and not in its content.
func (f *fakeAgent) shellScenario(ctx context.Context, session acp.SessionId) (acp.PromptResponse, error) {
	send := func(id acp.ToolCallId, status acp.ToolCallStatus, meta string) {
		update := acp.UpdateToolCall(id, acp.WithUpdateStatus(status))
		_ = json.Unmarshal([]byte(meta), &update.ToolCallUpdate.Meta)
		f.update(ctx, session, update)
	}
	for _, id := range []acp.ToolCallId{"shell-1", "shell-2", "shell-3"} {
		f.update(ctx, session, acp.StartToolCall(id, "go test "+string(id), acp.WithStartKind(acp.ToolKindExecute), acp.WithStartStatus(acp.ToolCallStatusInProgress)))
	}
	send("shell-1", acp.ToolCallStatusInProgress, `{"terminal_output_delta":{"data":"first line\r\n"}}`)
	send("shell-2", acp.ToolCallStatusInProgress, `{"terminal_output":{"data":"draft"}}`)
	send("shell-1", acp.ToolCallStatusInProgress, `{"terminal_output_delta":{"data":"second line\r\n"}}`)
	send("shell-1", acp.ToolCallStatusCompleted, `{"terminal_exit":{"exit_code":0}}`)
	send("shell-2", acp.ToolCallStatusFailed, `{"terminal_output":{"data":"whole text\n"},"terminal_exit":{"exit_code":3}}`)
	send("shell-3", acp.ToolCallStatusCompleted, `{"terminal_exit":{"exit_code":0}}`)
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

// twoQuestions asks for two approvals side by side.
func (f *fakeAgent) twoQuestions(ctx context.Context, session acp.SessionId) (acp.PromptResponse, error) {
	var wait sync.WaitGroup
	for _, name := range []string{"one", "two"} {
		f.update(ctx, session, acp.StartToolCall(acp.ToolCallId("ask-"+name), "Delete "+name,
			acp.WithStartKind(acp.ToolKindDelete), acp.WithStartStatus(acp.ToolCallStatusPending),
			acp.WithStartLocations([]acp.ToolCallLocation{{Path: "/work/" + name + ".txt"}})))
		wait.Go(func() {
			answer := f.ask(ctx, session, acp.ToolCallId("ask-"+name), acp.ToolKindDelete, allowOnceOptions)
			f.log(fakeLogEntry{Method: "answer-" + name, Value: answer})
			f.update(ctx, session, acp.UpdateToolCall(acp.ToolCallId("ask-"+name), acp.WithUpdateStatus(acp.ToolCallStatusCompleted)))
		})
	}
	wait.Wait()
	f.update(ctx, session, acp.UpdateAgentMessageText("Asked twice."))
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}
