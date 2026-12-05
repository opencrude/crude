package core

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/workspace/document"
)

func (a *actor) prepareNavigation(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	switch request.Method {
	case coreprotocol.LSPNavigationMethod:
		var in coreprotocol.NavigationRequest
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
			result, err := w.RequestLSPNavigation(ctx, owner, in.Source, in.Kind, in.Line, in.Col, in.IncludeDeclaration)
			if err != nil {
				return rpccall.Fault(request, "navigation_failed", err.Error())
			}
			return rpccall.Respond(request, coreprotocol.NavigationReply{Result: result})
		}, true
	case coreprotocol.LSPNavigationTargetMethod:
		var in coreprotocol.NavigationTargetRequest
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
			landing, err := w.InspectLSPNavigationTarget(ctx, owner, in.Boundary, in.WireVersion, in.Kind, in.Target)
			if err != nil {
				return rpccall.Fault(request, "navigation_target_failed", err.Error())
			}
			return rpccall.Respond(request, coreprotocol.NavigationReply{Landing: landing})
		}, true
	default:
		return nil, false
	}
}
