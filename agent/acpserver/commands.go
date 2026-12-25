package acpserver

import (
	"context"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/core/coreprotocol"
	"crude/types/conversation"
)

const commandCompact = "/compact"

// commandsDelay lets the answer to the session request reach the client before
// the first update of the session.
const commandsDelay = 100 * time.Millisecond

// offerCommands tells the client the commands that a prompt can hold. A
// protocol method has the other commands of Crude's composer, such as the
// session's mode and model.
func (l *live) offerCommands() {
	time.AfterFunc(commandsDelay, func() {
		l.update(acp.SessionUpdate{AvailableCommandsUpdate: &acp.SessionAvailableCommandsUpdate{AvailableCommands: []acp.AvailableCommand{{
			Name:        strings.TrimPrefix(commandCompact, "/"),
			Description: "Make the conversation shorter. Crude keeps a summary of the earlier part.",
		}}}})
	})
}

// compact makes the conversation of the session shorter and tells the client
// the result.
func (l *live) compact(ctx context.Context) (acp.PromptResponse, error) {
	var out conversation.CompactResultMsg
	if err := l.sp.call(ctx, coreprotocol.AgentCompact, &coreprotocol.AgentIDRequest{AgentID: l.agentID}, &out); err != nil {
		if ctx.Err() != nil {
			return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
		}
		return acp.PromptResponse{}, err
	}
	text := "The conversation is shorter now."
	switch {
	case out.Cancelled:
		return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
	case out.Error != "":
		text = out.Error
	case out.Desc != "":
		text = out.Desc
	}
	sent := make(chan struct{})
	l.update(acp.UpdateAgentMessageText(text))
	l.push(func(context.Context) { close(sent) })
	select {
	case <-sent:
	case <-l.done:
	case <-ctx.Done():
	}
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}
