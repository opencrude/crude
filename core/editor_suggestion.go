package core

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/workspace/document"
)

// prepareSuggestions serves editor suggestions on resource workers. Requests
// never run on the actor: they read the ledger and call the model.
func (a *actor) prepareSuggestions(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	switch request.Method {
	case coreprotocol.EditorSuggestMethod, coreprotocol.EditorSuggestReleaseMethod,
		coreprotocol.EditorSuggestStatusMethod, coreprotocol.EditorRecentEditsMethod:
	default:
		return nil, false
	}
	w := a.ws
	owner := document.Owner{ClientID: request.Owner.ClientID, Epoch: request.Owner.Epoch}
	bad := func(err error) (func(context.Context) coreprotocol.Response, bool) {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "invalid_request", err)
		}, true
	}
	switch request.Method {
	case coreprotocol.EditorSuggestMethod:
		var in coreprotocol.EditorSuggestRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		if in.Request.Automatic {
			policy := w.ErrandPolicy()
			if !policy.AllowsTyping(in.Request.ErrandGeneration) {
				return func(context.Context) coreprotocol.Response {
					return rpccall.FaultOf(request, "suggestion_failed", context.Canceled)
				}, true
			}
			in.Request.ErrandGeneration = policy.Generation
		}
		return func(ctx context.Context) coreprotocol.Response {
			result, err := w.RequestEditorSuggestion(ctx, owner, in.Request)
			if err != nil {
				return rpccall.FaultOf(request, "suggestion_failed", err)
			}
			return rpccall.Respond(request, coreprotocol.EditorSuggestReply{Result: result, Status: result.Status})
		}, true
	case coreprotocol.EditorSuggestReleaseMethod:
		var in coreprotocol.EditorSuggestReleaseRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		return func(context.Context) coreprotocol.Response {
			w.ReleaseEditorSuggestion(owner, in.ViewID, in.Sequence)
			return rpccall.Respond(request, coreprotocol.EditorSuggestReply{})
		}, true
	case coreprotocol.EditorSuggestStatusMethod:
		return func(ctx context.Context) coreprotocol.Response {
			return rpccall.Respond(request, coreprotocol.EditorSuggestReply{Status: w.EditorSuggestionStatus(ctx)})
		}, true
	default:
		var in coreprotocol.EditorRecentEditsRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		return func(context.Context) coreprotocol.Response {
			limit := min(max(in.Limit, 1), 64)
			return rpccall.Respond(request, coreprotocol.EditorSuggestReply{Edits: w.RecentEdits(owner, in.Path, limit)})
		}, true
	}
}
