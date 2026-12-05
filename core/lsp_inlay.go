package core

import (
	"context"
	"errors"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/workspace/document"
	"crude/workspace/livedoc"
)

func (a *actor) prepareInlay(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	switch request.Method {
	case coreprotocol.LSPInlayHintsMethod, coreprotocol.LSPInlayInspectMethod, coreprotocol.LSPInlayReleaseMethod:
	default:
		return nil, false
	}
	w := a.ws
	owner := document.Owner{ClientID: request.Owner.ClientID, Epoch: request.Owner.Epoch}
	if request.Method == coreprotocol.LSPInlayHintsMethod {
		var in coreprotocol.InlayHintsRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return func(context.Context) coreprotocol.Response {
				return rpccall.Fault(request, "invalid_request", err.Error())
			}, true
		}
		return func(ctx context.Context) coreprotocol.Response {
			set, err := w.RequestLSPInlayHints(ctx, owner, in.Source, in.ViewID, in.Sequence, in.Range)
			if errors.Is(err, livedoc.ErrInlayBusy) {
				return rpccall.Fault(request, "busy", err.Error())
			}
			if err != nil {
				return rpccall.Fault(request, "inlay_hints_failed", err.Error())
			}
			return rpccall.Respond(request, coreprotocol.InlayReply{Set: set})
		}, true
	}
	if request.Method == coreprotocol.LSPInlayInspectMethod {
		var in coreprotocol.InlayInspectRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return func(context.Context) coreprotocol.Response {
				return rpccall.Fault(request, "invalid_request", err.Error())
			}, true
		}
		return func(ctx context.Context) coreprotocol.Response {
			detail, err := w.InspectLSPInlayHint(ctx, owner, in.ID, in.Digest, in.Index, in.Resolve)
			if err != nil {
				return rpccall.Fault(request, "inlay_inspect_failed", err.Error())
			}
			return rpccall.Respond(request, coreprotocol.InlayReply{Inspection: detail})
		}, true
	}
	var in coreprotocol.InlayReleaseRequest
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
			return rpccall.Fault(request, "inlay_unavailable", "canonical source authority is unavailable")
		}
		if err := w.LiveDocuments.ReleaseLSPInlayHints(owner, in.ViewID, in.Sequence); err != nil {
			return rpccall.Fault(request, "inlay_release_failed", err.Error())
		}
		return rpccall.Respond(request, coreprotocol.InlayReply{})
	}, true
}
