package core

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/workspace/document"
)

// prepareProjectTools uses the same authenticated native-shell boundary as
// history protection. No semantic-domain command exposes the decision method.
func (a *actor) prepareProjectTools(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	if request.Method != coreprotocol.ProjectToolsReview && request.Method != coreprotocol.ProjectToolsDecide {
		return nil, false
	}
	owner := document.Owner{ClientID: request.Owner.ClientID, Epoch: request.Owner.Epoch}
	service := a.projectTools
	var review coreprotocol.ProjectToolsReviewRequest
	var decide coreprotocol.ProjectToolsDecideRequest
	var input coreprotocol.Target = &review
	if request.Method == coreprotocol.ProjectToolsDecide {
		input = &decide
	}
	if request.JSON || owner.ClientID == "" || owner.Epoch == 0 {
		return func(context.Context) coreprotocol.Response {
			return rpccall.Fault(request, "human_only", "Review and confirm project tools in Crude.")
		}, true
	}
	if err := rpccall.DecodeRequest(request, input); err != nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.Fault(request, "invalid_request", err.Error())
		}, true
	}
	return func(ctx context.Context) coreprotocol.Response {
		if service == nil {
			return rpccall.Fault(request, "setup_unavailable", "Code intelligence setup is unavailable. Reopen the folder and try again.")
		}
		if request.Method == coreprotocol.ProjectToolsReview {
			preview, err := service.Review(ctx, owner, review.Selection)
			out := rpccall.Respond(request, coreprotocol.ProjectToolsReviewResult{Preview: preview})
			if err != nil {
				out.Error = &coreprotocol.Fault{Code: "setup_failed", Message: err.Error()}
			}
			return out
		}
		result, err := service.Decide(ctx, owner, request.ID, decide.PreviewID, decide.SelectedIDs)
		out := rpccall.Respond(request, coreprotocol.ProjectToolsDecideResult{Result: result})
		if err != nil {
			out.Error = &coreprotocol.Fault{Code: "setup_failed", Message: err.Error()}
		}
		return out
	}, true
}
