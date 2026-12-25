package core

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
)

// prepareOpenWork serves the record of what is open in the project. The
// database owner orders reports from different windows.
func (a *actor) prepareOpenWork(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	db := a.ws.WorkspaceDB
	switch request.Method {
	case coreprotocol.OpenWork:
		return func(ctx context.Context) coreprotocol.Response {
			record, err := db.OpenWork(ctx)
			if err != nil {
				return rpccall.Fault(request, coreprotocol.FaultOpenWork, err.Error())
			}
			return rpccall.Respond(request, coreprotocol.OpenWorkResult{Record: record})
		}, true
	case coreprotocol.ReportOpenWork:
		var input coreprotocol.ReportOpenWorkRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return func(context.Context) coreprotocol.Response {
				return rpccall.Fault(request, "invalid_request", err.Error())
			}, true
		}
		return func(ctx context.Context) coreprotocol.Response {
			if err := db.ReportOpenWork(ctx, input.Change); err != nil {
				return rpccall.Fault(request, coreprotocol.FaultOpenWork, err.Error())
			}
			return rpccall.Respond(request, coreprotocol.Empty{})
		}, true
	}
	return nil, false
}
