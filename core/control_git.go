package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"crude/agent/safety"
	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/types/control"
	"crude/types/setting"
	"crude/workspace/gitrepo"
)

const (
	controlGitCommit = "git.commit"
	controlGitPush   = "git.push"
)

type controlGitInput struct {
	Message string   `json:"message"`
	Paths   []string `json:"paths"`
}

// decideControlGit lets the Git settings decide about a commit or a push that
// is not the person's own. Never refuses it. Ask me needs the person's answer,
// which only a caller with a prompt can get.
func (a *actor) decideControlGit(request control.Request, descriptor *control.Descriptor) error {
	access, action := "", "commit"
	switch request.CommandID {
	case controlGitCommit:
		access = a.ws.EffectiveAppSettings().Safety.AgentCommits
	case controlGitPush:
		access, action = a.ws.EffectiveAppSettings().Safety.AgentPushes, "push"
	default:
		return nil
	}
	switch setting.AgentGitOrDefault(access) {
	case setting.AgentGitNever:
		reason, suggestion := safety.GitRefusal(action)
		return errors.New(reason + " " + suggestion)
	case setting.AgentGitAsk:
		if request.Caller.Kind != control.AgentCaller {
			return errors.New("the Git settings let the user decide about each " + action + ", and this client cannot ask them")
		}
		descriptor.PersonDecides = true
	}
	return nil
}

// controlGit returns the repository of a commit or a push, and the files of a
// commit relative to it.
func (a *actor) controlGit(ctx context.Context, in control.Request) (service *gitrepo.Service, input controlGitInput, err error) {
	root, err := a.controlDomainRoot(ctx, in)
	if err != nil {
		return nil, input, err
	}
	if err := controlDecode(in.Input, &input); err != nil {
		return nil, input, err
	}
	service = a.ws.Git
	if service == nil {
		return nil, input, errors.New("git service is unavailable")
	}
	if root != a.ws.RootPath {
		preferences := service.Preferences()
		service = gitrepo.New(root)
		service.SetPreferences(preferences)
	}
	repository := ""
	for i, path := range input.Paths {
		absolute, err := controlCheckedPath(root, path, true)
		if err != nil {
			return nil, input, err
		}
		owner, err := service.RepositoryForPath(ctx, absolute)
		if err != nil {
			return nil, input, err
		}
		if repository != "" && owner != repository {
			return nil, input, errors.New("the files are in different repositories. Commit each repository on its own")
		}
		repository = owner
		if input.Paths[i], err = filepath.Rel(owner, absolute); err != nil {
			return nil, input, err
		}
	}
	if repository != "" {
		if service, err = service.Repository(repository); err != nil {
			return nil, input, err
		}
	}
	return service, input, nil
}

// describeControlGit puts what the commit or the push does into the question
// for the person. One that does nothing fails here, before it asks.
func (a *actor) describeControlGit(ctx context.Context, approval *control.ApprovalRequired) error {
	in := approval.Request
	if in.CommandID != controlGitCommit && in.CommandID != controlGitPush {
		return nil
	}
	service, input, err := a.controlGit(ctx, in)
	if err != nil {
		return err
	}
	if in.CommandID == controlGitCommit {
		message := strings.TrimSpace(input.Message)
		if message == "" {
			return errors.New("commit message is empty")
		}
		plan, err := service.PlanCommit(ctx, input.Paths)
		if err != nil {
			return err
		}
		approval.Prompt = control.ApprovalPrompt{
			Operation: "Commit",
			Question:  fmt.Sprintf("Commit %s to %s?", counted(len(plan.Files), "file"), plan.Branch),
			Subject:   message,
			Reason:    controlLines(plan.Files, len(plan.Files), 12),
		}
		return nil
	}
	plan, err := service.PlanPush(ctx)
	if err != nil {
		return err
	}
	if plan.Commits == 0 && !plan.New {
		return errors.New(plan.Target + " already has every commit of " + plan.Branch + ". There is nothing to push")
	}
	approval.Prompt = control.ApprovalPrompt{
		Operation: "Push",
		Question:  fmt.Sprintf("Push %s to %s?", counted(plan.Commits, "commit"), plan.Target),
		Subject:   controlLines(plan.Subjects, plan.Commits, 8),
	}
	if plan.New {
		approval.Prompt.Question = "Push the new branch " + plan.Branch + " to " + strings.TrimSuffix(plan.Target, "/"+plan.Branch) + "?"
	}
	return nil
}

func (a *actor) prepareControlGit(in control.Request, owner coreprotocol.Owner) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	request := coreprotocol.Request{ID: in.ID, Owner: owner, WorkspaceID: in.Target.WorkspaceID, Method: in.CommandID, Payload: in.Input, JSON: true}
	return wrapControlOperation(in, func(ctx context.Context) coreprotocol.Response {
		service, input, err := a.controlGit(ctx, in)
		if err != nil {
			return rpccall.Fault(request, "invalid_request", err.Error())
		}
		var value any
		if in.CommandID == controlGitCommit {
			value, err = service.CommitFiles(ctx, input.Message, input.Paths)
		} else {
			var plan gitrepo.PushPlan
			if plan, err = service.PlanPush(ctx); err == nil {
				value, err = plan, service.Push(ctx)
			}
		}
		if err != nil {
			return rpccall.Fault(request, "operation_failed", err.Error())
		}
		// A semantic-control value, not a separate typed RPC.
		return coreprotocol.Response{ID: request.ID, Value: value}
	}, func(coreprotocol.Response) error {
		a.changed(nil)
		a.queueState(coreprotocol.TopicGit)
		return nil
	})
}

// controlLines joins the first lines of a list of total and counts the rest.
func controlLines(lines []string, total, shown int) string {
	lines = lines[:min(len(lines), shown)]
	if rest := total - len(lines); rest > 0 && len(lines) > 0 {
		return strings.Join(lines, "\n") + fmt.Sprintf("\nand %d more", rest)
	}
	return strings.Join(lines, "\n")
}

func counted(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}
