package core

import (
	"context"
	"errors"
	"strings"
	"time"

	"crude/agent/collaboration"
	"crude/agent/session"
	"crude/types/conversation"
	"crude/types/usertext"
	"crude/workspace/agentstate"
	"crude/workspace/gitrepo"

	"crude/workspace/terminalruntime"

	"crude/core/coreprotocol"
	"crude/core/internal/gitservice"
	"crude/core/internal/rpccall"
	"crude/workspace"
	"crude/workspace/document"
)

func planReviewFault(request coreprotocol.Request, err error) coreprotocol.Response {
	if refusal, ok := errors.AsType[session.PlanReviewError](err); ok {
		return rpccall.FaultOf(request, coreprotocol.FaultPlanReviewRefused, usertext.InputError(refusal.UserText()))
	}
	return rpccall.FaultOf(request, "plan_review_failed", err)
}

// prepareAgentCompaction publishes the session's decision before an idle
// worker starts. Both /compact and the control command enter here.
func (a *actor) prepareAgentCompaction(id string, target *collaboration.Agent) (session.PreparedCompaction, conversation.CompactResultMsg) {
	prepared, result := a.ws.PrepareCompactForAgent(id, target)
	if prepared.Run == nil {
		if result.OperationID != "" {
			a.changed([]string{id})
		}
	} else if reduced := a.ws.ApplyAgentEvent(agentstate.Event{Type: "context_compaction_started", AgentID: id, Data: prepared.Started}); reduced.Accepted {
		a.reduced(reduced)
	}
	return prepared, result
}

// prepareOwner serves owner operations whose exact target is resolved on the
// actor (where the local shell resolved it) but whose I/O runs on a worker.
func (a *actor) prepareOwner(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	if run, handled := a.prepareCoreRestart(request); handled {
		return run, true
	}
	ws := a.ws
	bad := func(err error) (func(context.Context) coreprotocol.Response, bool) {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "invalid_request", err)
		}, true
	}
	done := func(value coreprotocol.Value) (func(context.Context) coreprotocol.Response, bool) {
		return func(context.Context) coreprotocol.Response { return rpccall.RespondValue(request, value) }, true
	}
	switch request.Method {
	case coreprotocol.WorkspaceOpenFolder:
		if err := rpccall.DecodeRequest(request, &coreprotocol.Empty{}); err != nil {
			return bad(err)
		}
		a.openProjectFolder()
		docs := ws.LiveDocuments
		owner := document.Owner{ClientID: request.Owner.ClientID, Epoch: request.Owner.Epoch}
		return func(context.Context) coreprotocol.Response {
			docs.OpenFolder(owner)
			return rpccall.Respond(request, coreprotocol.Empty{})
		}, true
	case coreprotocol.AgentRecover, coreprotocol.AgentRecoverCancel:
		var in coreprotocol.RecoveryRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		run := ws.PrepareAgentRecovery(in.AgentID, in.IncidentID, in.Generation)
		if request.Method == coreprotocol.AgentRecoverCancel {
			if node := ws.AgentMgr.Node(in.AgentID); node != nil && node.State.ActiveCompaction.OperationID != "" {
				return done(wire(coreprotocol.BoolResult{Error: coreprotocol.NewFault("", usertext.InputError("Stop the compaction first."))}))
			}
			run = ws.PrepareCancelAgentRecovery(in.AgentID, in.IncidentID, in.Generation)
		}
		if run == nil {
			return done(wire(coreprotocol.BoolResult{Error: coreprotocol.NewFault("", usertext.InputError("No open session has this agent. Open its session, then try again."))}))
		}
		return func(context.Context) coreprotocol.Response {
			if err := run(); err != nil {
				return rpccall.Respond(request, coreprotocol.BoolResult{Error: coreprotocol.NewFault("", err)})
			}
			return rpccall.Respond(request, coreprotocol.BoolResult{OK: true})
		}, true
	case coreprotocol.AgentReview, coreprotocol.ChildConnection:
		var run func(context.Context) error
		if request.Method == coreprotocol.AgentReview {
			var in coreprotocol.AgentReviewRequest
			if err := rpccall.DecodeRequest(request, &in); err != nil {
				return bad(err)
			}
			run = ws.PrepareAgentReview(in.AgentID, in.SessionID, in.Mode)
		} else {
			var in coreprotocol.ChildConnectionRequest
			if err := rpccall.DecodeRequest(request, &in); err != nil {
				return bad(err)
			}
			run = ws.PrepareChildConnection(in.AgentID, in.SessionID, in.Choice)
		}
		if run == nil {
			return done(wire(coreprotocol.BoolResult{Error: coreprotocol.NewFault("", usertext.InputError("The agent changed. Open the menu again."))}))
		}
		return func(ctx context.Context) coreprotocol.Response {
			if err := run(ctx); err != nil {
				return rpccall.Respond(request, coreprotocol.BoolResult{Error: coreprotocol.NewFault("", err)})
			}
			return rpccall.Respond(request, coreprotocol.BoolResult{OK: true})
		}, true
	case coreprotocol.ShellAccess:
		return a.prepareShellAccess(request), true
	case coreprotocol.AgentPlanMode:
		var in coreprotocol.AgentPlanModeRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		run, err := ws.PrepareSetPlanMode(in.AgentID, in.Enabled)
		if err != nil {
			return done(wire(coreprotocol.BoolResult{Error: coreprotocol.NewFault("", err)}))
		}
		return func(context.Context) coreprotocol.Response {
			if err := run(); err != nil {
				return rpccall.Respond(request, coreprotocol.BoolResult{Error: coreprotocol.NewFault("", err)})
			}
			return rpccall.Respond(request, coreprotocol.BoolResult{OK: true})
		}, true
	case coreprotocol.AgentPlanEvidence:
		var in coreprotocol.AgentPlanEvidenceRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		run, err := ws.PrepareReadPlanEvidence(in.AgentID, in.Revision, in.Digest)
		if err != nil {
			return func(context.Context) coreprotocol.Response { return planReviewFault(request, err) }, true
		}
		return func(ctx context.Context) coreprotocol.Response {
			if err := ctx.Err(); err != nil {
				return rpccall.FaultOf(request, "cancelled", err)
			}
			text, err := run()
			if err != nil {
				return planReviewFault(request, err)
			}
			return rpccall.Respond(request, coreprotocol.AgentPlanEvidenceResult{Text: text})
		}, true
	case coreprotocol.AgentPlanReviewOpen:
		var in coreprotocol.AgentPlanReviewOpenRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		run, err := ws.PrepareOpenPlanRevision(in.AgentID, in.Revision)
		if err != nil {
			return func(context.Context) coreprotocol.Response { return planReviewFault(request, err) }, true
		}
		return func(context.Context) coreprotocol.Response {
			path, err := run()
			if err != nil {
				return planReviewFault(request, err)
			}
			return rpccall.Respond(request, coreprotocol.AgentPlanReviewOpenResult{Path: path})
		}, true
	case coreprotocol.AgentPlanComment:
		var in coreprotocol.AgentPlanCommentRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		run, err := ws.PrepareEditPlanComment(in.AgentID, in.Edit)
		if err != nil {
			return func(context.Context) coreprotocol.Response { return planReviewFault(request, err) }, true
		}
		return func(context.Context) coreprotocol.Response {
			if err := run(); err != nil {
				return planReviewFault(request, err)
			}
			return rpccall.Respond(request, coreprotocol.Empty{})
		}, true
	case coreprotocol.AgentPlanSettle:
		var in coreprotocol.AgentPlanSettleRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		input := humanInput(request, coreprotocol.InputRequest{AgentID: in.AgentID})
		a.bindInputExecution(&input, in.AgentID)
		run, err := ws.PrepareSettlePlanReview(in.AgentID, in.Settle, input)
		if err != nil {
			return func(context.Context) coreprotocol.Response { return planReviewFault(request, err) }, true
		}
		return func(ctx context.Context) coreprotocol.Response {
			settlement, err := run(ctx)
			if err != nil {
				return planReviewFault(request, err)
			}
			return rpccall.Respond(request, coreprotocol.AgentPlanSettleResult{Settlement: settlement})
		}, true
	case coreprotocol.AgentGoal:
		var in coreprotocol.AgentGoalRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		run, err := ws.PrepareGoalAction(in.AgentID, in.Action, in.Objective)
		if err != nil {
			return done(wire(coreprotocol.AgentGoalResult{Error: coreprotocol.NewFault("", err)}))
		}
		return func(context.Context) coreprotocol.Response {
			goal, present, err := run()
			if err != nil {
				return rpccall.Respond(request, coreprotocol.AgentGoalResult{Error: coreprotocol.NewFault("", err)})
			}
			out := coreprotocol.AgentGoalResult{}
			if present {
				out.Goal = &goal
			}
			return rpccall.Respond(request, out)
		}, true
	case coreprotocol.AgentLoop:
		var in coreprotocol.AgentLoopRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		run, err := ws.PrepareLoopAction(in.AgentID, in.Action, in.ID, in.Prompt, time.Duration(in.Interval))
		if err != nil {
			return done(wire(coreprotocol.BoolResult{Error: coreprotocol.NewFault("", err)}))
		}
		return func(context.Context) coreprotocol.Response {
			if err := run(); err != nil {
				return rpccall.Respond(request, coreprotocol.BoolResult{Error: coreprotocol.NewFault("", err)})
			}
			return rpccall.Respond(request, coreprotocol.BoolResult{OK: true})
		}, true
	case coreprotocol.AgentStopCommand:
		var in coreprotocol.StopCommandRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		stop, err := ws.PrepareAsyncCommandTermination(in.AgentID, in.Ref)
		if err != nil {
			return done(wire(coreprotocol.BoolResult{Error: coreprotocol.NewFault("", err)}))
		}
		return func(context.Context) coreprotocol.Response {
			if err := stop(); err != nil {
				return rpccall.Respond(request, coreprotocol.BoolResult{Error: coreprotocol.NewFault("", err)})
			}
			return rpccall.Respond(request, coreprotocol.BoolResult{OK: true})
		}, true
	case coreprotocol.AgentCommands:
		var in coreprotocol.AgentIDRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		return func(context.Context) coreprotocol.Response {
			return rpccall.Respond(request, coreprotocol.AgentCommandsResult{Commands: ws.AgentCommands(in.AgentID)})
		}, true
	case coreprotocol.AgentCompact:
		var in coreprotocol.AgentIDRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		// The owning session alone decides admission: it compacts now, after
		// a finishing turn, or at the active turn's next step.
		prepared, result := a.prepareAgentCompaction(in.AgentID, nil)
		if prepared.Run == nil {
			return done(wire(result))
		}
		return func(ctx context.Context) coreprotocol.Response {
			// Actor shutdown and exact request cancellation own the admitted job;
			// joining workers must not wait forever for a provider extraction.
			stop := context.AfterFunc(ctx, prepared.Cancel)
			defer stop()
			return rpccall.Respond(request, prepared.Run())
		}, true
	case coreprotocol.CommandViewOpen:
		var in coreprotocol.CommandViewOpenRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		owner := terminalruntime.Controller{ClientID: request.Owner.ClientID, Epoch: request.Owner.Epoch}
		open, err := ws.PrepareOpenCommandView(in.AgentID, in.Ref, owner, in.Cols, in.Rows)
		if err != nil {
			return bad(err)
		}
		return func(ctx context.Context) coreprotocol.Response {
			value, err := open(ctx)
			if err != nil {
				return rpccall.FaultOf(request, "unavailable", err)
			}
			if err := ctx.Err(); err != nil {
				ws.Terminals.Close(value.ID)
				return rpccall.FaultOf(request, "cancelled", err)
			}
			return rpccall.Respond(request, value)
		}, true
	case coreprotocol.HistoryUndoScopes:
		var in coreprotocol.UndoScopesRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		service := ws.HistoryService
		return func(context.Context) coreprotocol.Response {
			if service == nil {
				return rpccall.Fault(request, "unavailable", "local history is unavailable")
			}
			scopes, err := service.AgentUndoableScopes(in.SessionID, in.AgentID)
			if err != nil {
				return rpccall.FaultOf(request, "history_failed", err)
			}
			return rpccall.Respond(request, coreprotocol.UndoScopesResult{Scopes: scopes})
		}, true
	case coreprotocol.GitStagePaths, coreprotocol.GitUnstagePaths:
		var in coreprotocol.GitPathsRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		if ws.Git == nil {
			ws.Git = gitrepo.New(ws.RootPath)
		}
		git := ws.Git
		stage := request.Method == coreprotocol.GitStagePaths
		return func(ctx context.Context) coreprotocol.Response {
			git, err := gitservice.ResolveRepository(ctx, git, in.RepositoryRoot, true)
			if err != nil {
				return rpccall.FaultOf(request, "git_failed", err)
			}
			if stage {
				err = git.Stage(ctx, in.Paths...)
			} else {
				err = git.Unstage(ctx, in.Paths...)
			}
			if err != nil {
				return rpccall.FaultOf(request, "git_failed", err)
			}
			return rpccall.Respond(request, coreprotocol.BoolResult{OK: true})
		}, true
	case coreprotocol.GitCommitModel:
		writer, err := ws.PrepareCommitMessageWriter()
		if err != nil {
			return func(context.Context) coreprotocol.Response { return rpccall.FaultOf(request, "unavailable", err) }, true
		}
		return done(coreprotocol.CommitModelResult{Model: writer.Model})
	case coreprotocol.GitExplain:
		var in coreprotocol.GitExplainRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		writer, err := ws.PrepareCommitMessageWriter()
		git := ws.Git
		return func(ctx context.Context) coreprotocol.Response {
			if err != nil {
				return rpccall.FaultOf(request, "unavailable", err)
			}
			if in.RepositoryRoot == "" {
				return rpccall.FaultOf(request, "git_failed", gitrepo.ErrReviewStale)
			}
			service, err := gitservice.ResolveRepository(ctx, git, in.RepositoryRoot, true)
			if err != nil {
				return rpccall.FaultOf(request, "git_failed", err)
			}
			answer, err := writer.ForRepository(service).ReviewGit(ctx, in.Selection)
			if err != nil {
				return rpccall.FaultOf(request, "generation_failed", err)
			}
			return rpccall.Respond(request, coreprotocol.GitExplainResult{Answer: answer})
		}, true
	case coreprotocol.GitCommitMessage:
		var in coreprotocol.CommitMessageRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		writer, err := ws.PrepareCommitMessageWriter()
		if err != nil {
			return func(context.Context) coreprotocol.Response { return rpccall.FaultOf(request, "unavailable", err) }, true
		}
		git := ws.Git
		progress := a.progressSink(request)
		return func(ctx context.Context) coreprotocol.Response {
			draft := writer
			if in.RepositoryRoot != "" {
				service, err := gitservice.ResolveRepository(ctx, git, in.RepositoryRoot, true)
				if err != nil {
					return rpccall.FaultOf(request, "git_failed", err)
				}
				draft = writer.ForRepository(service)
			}
			message, err := draft.Write(ctx, in.Stage, progress)
			if err != nil {
				if errors.Is(err, workspace.ErrGitNoChanges) {
					return rpccall.FaultOf(request, "git_no_changes", err)
				}
				return rpccall.FaultOf(request, "generation_failed", err)
			}
			return rpccall.Respond(request, coreprotocol.CommitMessageResult{Message: message})
		}, true
	case coreprotocol.VoiceAnswer:
		var in coreprotocol.VoiceAnswerRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		reader, err := ws.PrepareVoiceAnswer()
		if err != nil {
			return func(context.Context) coreprotocol.Response { return rpccall.FaultOf(request, "unavailable", err) }, true
		}
		return func(ctx context.Context) coreprotocol.Response {
			answer, err := reader.Read(ctx, in.Question)
			if err != nil {
				return rpccall.FaultOf(request, "generation_failed", err)
			}
			return rpccall.Respond(request, coreprotocol.VoiceAnswerResult{Answer: answer})
		}, true
	case coreprotocol.VoiceModels:
		var in coreprotocol.VoiceModelsRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad(err)
		}
		list, err := ws.PrepareVoiceModels(in.AccountID, in.Kind)
		if err != nil {
			return func(context.Context) coreprotocol.Response { return rpccall.FaultOf(request, "unavailable", err) }, true
		}
		return func(ctx context.Context) coreprotocol.Response {
			models, err := list(ctx)
			if err != nil {
				return rpccall.FaultOf(request, "models_failed", err)
			}
			return rpccall.Respond(request, coreprotocol.VoiceModelsResult{Models: models})
		}, true
	}
	return nil, false
}

// ownerMutation reports which owner operations are journaled.
func ownerMutation(method string) bool {
	if coreRestartMethod(method) {
		return method != coreprotocol.CoreRestartInspect
	}
	switch method {
	case coreprotocol.WorkspaceOpenFolder, coreprotocol.AgentRecover, coreprotocol.AgentRecoverCancel, coreprotocol.AgentStopCommand, coreprotocol.AgentCompact, coreprotocol.AgentReview, coreprotocol.ChildConnection, coreprotocol.ShellAccess, coreprotocol.AgentPlanMode, coreprotocol.AgentGoal, coreprotocol.AgentLoop,
		coreprotocol.AgentPlanReviewOpen, coreprotocol.AgentPlanComment, coreprotocol.AgentPlanSettle,
		coreprotocol.WorkspaceOverridesSet,
		coreprotocol.GitStagePaths, coreprotocol.GitUnstagePaths:
		return true
	}
	return false
}

func ownerOperation(method string) bool {
	if coreRestartMethod(method) {
		return true
	}
	switch method {
	case coreprotocol.WorkspaceOpenFolder, coreprotocol.AgentRecover, coreprotocol.AgentRecoverCancel, coreprotocol.AgentStopCommand, coreprotocol.AgentCompact, coreprotocol.AgentReview, coreprotocol.ChildConnection, coreprotocol.ShellAccess, coreprotocol.AgentPlanMode, coreprotocol.AgentGoal, coreprotocol.AgentLoop,
		coreprotocol.AgentPlanReviewOpen, coreprotocol.AgentPlanComment, coreprotocol.AgentPlanSettle,
		coreprotocol.HistoryUndoScopes, coreprotocol.CommandViewOpen, coreprotocol.AgentPlanEvidence, coreprotocol.AgentCommands,
		coreprotocol.GitStagePaths, coreprotocol.GitUnstagePaths, coreprotocol.GitCommitModel, coreprotocol.GitExplain, coreprotocol.GitCommitMessage, coreprotocol.VoiceAnswer, coreprotocol.VoiceModels:
		return true
	}
	return false
}

// progressSink streams request-scoped partial output to the requesting shell
// only. Tokens accumulate; throttled publications carry the running text, so
// none is lost. The response carries the authoritative result.
func (a *actor) progressSink(request coreprotocol.Request) func(string) {
	var text strings.Builder
	var last time.Time
	return func(token string) {
		text.WriteString(token)
		if time.Since(last) < 50*time.Millisecond {
			return
		}
		last = time.Now()
		if a.progress != nil {
			a.progress(request.Owner, coreprotocol.Progress{RequestID: request.ID, Text: text.String()})
		}
	}
}
