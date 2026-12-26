package turnloop

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"

	"crude/agent/provider"
)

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

type driverBox struct{ runner ExternalRunner }

var driver atomic.Pointer[driverBox]

func init() { driver.Store(&driverBox{}) }

// SetDriver installs the runner of agents on an MCP client account. The
// connected client is the agent's brain: it calls the agent's own tools over
// MCP, and the turn loop runs each call as it runs a tool call of a model API,
// with the same approvals, transcript, steering and recovery. agent/mcphost
// implements it.
func SetDriver(runner ExternalRunner) { driver.Store(&driverBox{runner: runner}) }

// externalRunner returns what runs the turns of this agent in place of a model
// API: an agent program, or the MCP client that drives a session's main agent.
// It is nil for a model API, and for an MCP client account that nothing can
// drive.
func (a *Agent) externalRunner() ExternalRunner {
	switch {
	case a.Provider.IsExternalAgent():
		return a.External
	case a.Provider.IsDriven() && a.Depth == 0 && a.runSessionID != "":
		return driver.Load().runner
	}
	return nil
}

// noDriverText is why a driven agent stops when this process serves no MCP.
const noDriverText = "Crude's MCP server is not running in this process, so no MCP client can drive this agent. Choose another model, or turn on the MCP client account in Settings."

// subagentDrivenText is why a subagent on an MCP client account stops.
const subagentDrivenText = "An MCP client drives only a main agent. Choose another model for this agent in Settings."

// completeDriven answers a model request of an agent on an MCP client account.
// The client itself gets no such request (externalRunner): a background job
// (titles, memory, summaries) gets ErrExternalAgent, as for an agent program,
// and a subagent stops for the person to choose another model.
func (a *Agent) completeDriven(
	msgs []provider.ChatMessage,
	emit func(token string),
	onRequestAccepted func(),
	requestOptions completionRequestOptions,
) (completionResult, error) {
	switch {
	case a.runSessionID == "":
		return completionResult{}, provider.ErrExternalAgent
	case requestOptions.compaction:
		// The client keeps its own context; Crude's summary of a driven
		// session is the record of what the client did.
		if onRequestAccepted != nil {
			onRequestAccepted()
		}
		summary := drivenSummary(msgs)
		if emit != nil {
			emit(summary)
		}
		return completionResult{
			Content: summary, FinishReason: "stop",
			ReplayScope: a.Provider.ReplayScope(), ReplaySourceModel: a.Model, ReplayAccount: a.Provider.AccountID,
		}, nil
	case a.Depth > 0:
		return completionResult{}, &provider.SetupError{Message: subagentDrivenText}
	}
	return completionResult{}, &provider.SetupError{Message: noDriverText}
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
			out.WriteString("\n- ")
			out.WriteString(request)
		}
	}
	if len(calls) > 0 {
		out.WriteString("\n\nLatest tool calls:")
		for _, call := range calls[max(0, len(calls)-drivenSummaryCalls):] {
			out.WriteString("\n- ")
			out.WriteString(call)
		}
	}
	return out.String()
}
