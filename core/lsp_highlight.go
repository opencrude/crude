package core

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/workspace/document"
)

func (a *actor) prepareHighlights(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	if request.Method != coreprotocol.LSPHighlightsMethod {
		return nil, false
	}
	var in coreprotocol.HighlightsRequest
	if err := rpccall.DecodeRequest(request, &in); err != nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.Fault(request, "invalid_request", err.Error())
		}, true
	}
	owner := document.Owner{ClientID: request.Owner.ClientID, Epoch: request.Owner.Epoch}
	w := a.ws
	return func(ctx context.Context) coreprotocol.Response {
		if err := ctx.Err(); err != nil {
			return rpccall.Fault(request, "cancelled", err.Error())
		}
		result, err := w.RequestLSPHighlights(ctx, owner, in.Source, in.Line, in.Col)
		if err != nil {
			return rpccall.Fault(request, "highlights_failed", err.Error())
		}
		return rpccall.Respond(request, coreprotocol.HighlightsReply{Result: result})
	}, true
}
