package turnloop

import (
	"context"
	"errors"
	"fmt"
	rand2 "math/rand/v2"
	"strings"
	"sync/atomic"

	"crude/agent/provider"
)

// Driver gives the model steps of an agent on an MCP client account to the
// connected client. The client is the agent's brain: it calls the agent's
// own tools over MCP, and the turn loop runs each call exactly as it runs a
// tool call of a model API, with the same approvals, transcript, steering
// and recovery. agent/mcphost implements it.
type Driver interface {
	// Step reports the context of one model step and returns what the
	// client did: tool calls to run, or text that ends the turn. Step
	// returns when the client calls tools, when the client stays idle long
	// enough to end the turn, or when ctx ends.
	Step(ctx context.Context, step *DrivenStep) (DrivenReply, error)
}

// DrivenStep is one model step of a driven agent.
type DrivenStep struct {
	// Provider is the MCP client account; Model names the client.
	Provider *provider.Provider
	Model    string
	// SessionID and AgentID name the Crude session and its main agent.
	SessionID string
	AgentID   string
	// Folder is the agent's working folder.
	Folder string
	// Messages is the active context, with the system message first.
	Messages []provider.ChatMessage
	// Tools are the agent's tools for this step: the same set that a model
	// API would get.
	Tools []provider.ToolDef
}

// DrivenReply is what the client did in one step.
type DrivenReply struct {
	// Text ends the turn when ToolCalls is empty.
	Text      string
	ToolCalls []provider.ToolCall
}

// ErrNotDriven is the answer of WakeSession when the session's main agent
// uses another model now: the client's tool call then gives it no work.
var ErrNotDriven = errors.New("the agent uses another model now")

// ErrSessionClosed is the answer of WakeSession when the session is not
// open in this process.
var ErrSessionClosed = errors.New("the session is not open")

// SessionWaker starts a turn of an open session's main agent with text as
// its input, while the agent uses the MCP client account and model. The
// session package installs it.
type SessionWaker func(ctx context.Context, sessionID, account, model, text string) error

type wakerBox struct{ wake SessionWaker }

var sessionWaker atomic.Pointer[wakerBox]

func init() { sessionWaker.Store(&wakerBox{}) }

// SetSessionWaker installs the waker of open sessions.
func SetSessionWaker(wake SessionWaker) {
	sessionWaker.Store(&wakerBox{wake: wake})
}

// WakeSession starts a turn of an open session for its MCP client.
func WakeSession(ctx context.Context, sessionID, account, model, text string) error {
	wake := sessionWaker.Load().wake
	if wake == nil {
		return ErrSessionClosed
	}
	return wake(ctx, sessionID, account, model, text)
}

type driverBox struct{ driver Driver }

var drivenDriver atomic.Pointer[driverBox]

func init() { drivenDriver.Store(&driverBox{}) }

// SetDriver installs the driver of MCP client accounts.
func SetDriver(driver Driver) {
	drivenDriver.Store(&driverBox{driver: driver})
}

// noDriverText is why a driven agent stops when this process serves no MCP.
const noDriverText = "Crude's MCP server is not running in this process, so no MCP client can drive this agent. Choose another model, or turn on the MCP client account in Settings."

// subagentDrivenText is why a subagent on an MCP client account stops.
const subagentDrivenText = "An MCP client drives only a main agent. Choose another model for this agent in Settings."

// completeDriven is one model step of an agent on an MCP client account.
// Only a session's main run gives steps to the client: a background job
// (titles, memory, summaries) gets ErrExternalAgent, as for an agent
// program, and a subagent stops for the person to choose another model.
func (a *Agent) completeDriven(
	ctx context.Context,
	msgs []provider.ChatMessage,
	tools []provider.ToolDef,
	emit func(token string),
	onToolCallStart func(internalID, id, name string),
	onToolCallDelta func(internalID, id, name, accumulatedArgs string),
	onRequestAccepted func(),
	requestOptions completionRequestOptions,
) (completionResult, error) {
	if a.runSessionID == "" {
		return completionResult{}, provider.ErrExternalAgent
	}
	result := completionResult{
		ReplayScope:       a.Provider.ReplayScope(),
		ReplaySourceModel: a.Model,
		ReplayAccount:     a.Provider.AccountID,
		FinishReason:      "stop",
	}
	if onRequestAccepted != nil {
		onRequestAccepted()
	}
	text := func(content string) (completionResult, error) {
		result.Content = content
		if emit != nil {
			emit(content)
		}
		return result, nil
	}
	if requestOptions.compaction {
		// The client keeps its own context; Crude's summary of a driven
		// session is the record of what the client did.
		return text(drivenSummary(msgs))
	}
	if a.Depth > 0 {
		return completionResult{}, &provider.SetupError{Message: subagentDrivenText}
	}
	driver := drivenDriver.Load().driver
	if driver == nil {
		return completionResult{}, &provider.SetupError{Message: noDriverText}
	}
	reply, err := driver.Step(ctx, &DrivenStep{
		Provider: a.Provider, Model: a.Model, SessionID: a.runSessionID,
		AgentID: string(a.AgentID), Folder: a.WorkDir,
		Messages: msgs, Tools: tools,
	})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return completionResult{}, cancellationError("MCP client step cancelled", ctxErr)
		}
		return completionResult{}, err
	}
	if len(reply.ToolCalls) == 0 {
		return text(reply.Text)
	}
	result.FinishReason = "tool_calls"
	result.Content = reply.Text
	if reply.Text != "" && emit != nil {
		emit(reply.Text)
	}
	for i, call := range reply.ToolCalls {
		call.Index = i
		if call.Type == "" {
			call.Type = "function"
		}
		if call.InternalID == "" {
			call.InternalID = fmt.Sprintf("tool-%016x%016x", rand2.Uint64(), rand2.Uint64())
		}
		if onToolCallStart != nil {
			onToolCallStart(call.InternalID, call.ID, call.Function.Name)
		}
		if onToolCallDelta != nil {
			onToolCallDelta(call.InternalID, call.ID, call.Function.Name, call.Function.Arguments)
		}
		result.ToolCalls = append(result.ToolCalls, call)
	}
	return result, nil
}

// drivenSummaryCalls is the number of latest tool calls that the summary of
// a driven session names.
const drivenSummaryCalls = 40

// drivenSummary is the checkpoint of a driven session: the person's
// requests and the client's latest tool calls. No model writes it.
func drivenSummary(msgs []provider.ChatMessage) string {
	var requests, calls []string
	for _, message := range msgs {
		switch {
		case message.Role == "user" && message.IsGenuineUserInput():
			if text := strings.TrimSpace(message.ContentString()); text != "" {
				requests = append(requests, clipReviewText(text, 600))
			}
		case message.Role == "assistant":
			for _, call := range message.ToolCalls {
				calls = append(calls, reviewActionSummary(call))
			}
		}
	}
	var out strings.Builder
	out.WriteString("An MCP client drove this agent with Crude's tools.")
	if len(requests) > 0 {
		out.WriteString("\n\nRequests in this session:")
		for _, request := range requests[max(0, len(requests)-12):] {
			out.WriteString("\n- " + request)
		}
	}
	if len(calls) > 0 {
		out.WriteString("\n\nLatest tool calls:")
		for _, call := range calls[max(0, len(calls)-drivenSummaryCalls):] {
			out.WriteString("\n- " + call)
		}
	}
	return out.String()
}
