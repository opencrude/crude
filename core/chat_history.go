package core

import (
	"context"
	"crude/types/usertext"

	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/workspace"
	"crude/workspace/projectstore"
)

func (a *actor) prepareChatHistory(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	var input coreprotocol.ChatHistoryRequest
	if err := rpccall.DecodeRequest(request, &input); err != nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "invalid_request", err)
		}, true
	}
	if input.Limit < 1 || input.Limit > 256 {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "invalid_request", usertext.InputError("Choose a history page of 1 to 256 messages."))
		}, true
	}
	owner := a.ws.SessionsByAgent[input.AgentID]
	if owner == nil || owner.AgentID != input.AgentID || owner.DB == nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "session_missing", usertext.InputError("Open the session before reading its history."))
		}, true
	}
	path, pathErr := projectstore.SessionDBPath(a.ws.RootPath, owner.SessionID)
	id, board, log := owner.SessionID, a.ws.Collaboration, a.ws.Logger
	return serviceCall(request, func(ctx context.Context, req coreprotocol.ChatHistoryRequest) (coreprotocol.ChatHistoryPage, error) {
		if pathErr != nil {
			return coreprotocol.ChatHistoryPage{}, pathErr
		}
		if err := ctx.Err(); err != nil {
			return coreprotocol.ChatHistoryPage{}, err
		}
		reader, err := sessiondb.OpenReader(path, 1)
		if err != nil {
			return coreprotocol.ChatHistoryPage{}, err
		}
		defer reader.Close()
		messages, before, err := workspace.ReadChatPage(ctx, reader, board, id, req.AgentID, req.Before, req.Limit, log)
		if err != nil {
			return coreprotocol.ChatHistoryPage{}, err
		}
		return coreprotocol.ChatHistoryPage{Messages: messages, Before: before}, ctx.Err()
	})
}
