package core

import (
	"context"
	"errors"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/workspace/document"
	"crude/workspace/livedoc"
)

func (a *actor) prepareSemantic(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	if request.Method != coreprotocol.LSPSemanticMethod && request.Method != coreprotocol.LSPSemanticReleaseMethod {
		return nil, false
	}
	owner := document.Owner{ClientID: request.Owner.ClientID, Epoch: request.Owner.Epoch}
	w := a.ws
	if request.Method == coreprotocol.LSPSemanticMethod {
		var in coreprotocol.SemanticRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return func(context.Context) coreprotocol.Response {
				return rpccall.Fault(request, "invalid_request", err.Error())
			}, true
		}
		return func(ctx context.Context) coreprotocol.Response {
			set, err := w.RequestLSPSemantic(ctx, owner, in.Source, in.ViewID, in.Sequence, in.Range)
			if errors.Is(err, livedoc.ErrSemanticBusy) {
				return rpccall.Fault(request, "busy", err.Error())
			}
			if err != nil {
				return rpccall.Fault(request, "semantic_tokens_failed", err.Error())
			}
			return rpccall.Respond(request, coreprotocol.SemanticReply{Set: set})
		}, true
	}
	var in coreprotocol.SemanticReleaseRequest
	if err := rpccall.DecodeRequest(request, &in); err != nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.Fault(request, "invalid_request", err.Error())
		}, true
	}
	return func(ctx context.Context) coreprotocol.Response {
		if err := ctx.Err(); err != nil {
			return rpccall.Fault(request, "cancelled", err.Error())
		}
		if w.LiveDocuments == nil {
			return rpccall.Fault(request, "semantic_tokens_unavailable", "shared source is unavailable")
		}
		if err := w.LiveDocuments.ReleaseLSPSemantic(owner, in.ViewID, in.Sequence); err != nil {
			return rpccall.Fault(request, "semantic_release_failed", err.Error())
		}
		return rpccall.Respond(request, coreprotocol.SemanticReply{})
	}, true
}
