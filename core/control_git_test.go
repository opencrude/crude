package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/agent/collaboration"
	"crude/core/coreprotocol"
	"crude/internal/testgit"
	"crude/types/control"
	"crude/types/setting"
)

// An agent commits its own files and pushes through Crude, and the Git settings
// decide: as usual, only with the person's own answer, or never.
func TestControlGitFollowsTheGitSettings(t *testing.T) {
	a := controlExecutionFixture(t)
	ctx := t.Context()
	root := a.ws.RootPath
	origin := filepath.Join(t.TempDir(), "origin.git")
	testgit.Must(t, "", "init", "--bare", "-b", "main", origin)
	testgit.Must(t, root, "remote", "add", "origin", origin)
	testgit.Write(t, filepath.Join(root, "mine.txt"), "mine\n")
	testgit.Write(t, filepath.Join(root, "theirs.txt"), "theirs\n")
	testgit.Must(t, root, "add", "theirs.txt")

	head, err := a.ws.Git.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	branch := head.Branch

	store := a.ws.Collaboration
	agent, err := store.RegisterAgent(ctx, collaboration.AgentRegistration{ID: "git-agent", Name: "Kaleo", SessionID: "git", OwnerInstance: "git-test"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.StartRun(ctx, collaboration.StartRunRequest{AgentID: agent.ID, RuntimeEpoch: agent.RuntimeEpoch, Origin: collaboration.OriginPeer})
	if err != nil {
		t.Fatal(err)
	}
	decide := func(commits, pushes string) {
		t.Helper()
		app := a.ws.AppDefaults()
		app.Safety.AgentCommits, app.Safety.AgentPushes = commits, pushes
		a.ws.SetAppDefaults(app)
	}
	request := func(command string, input any) control.Request {
		raw, _ := json.Marshal(input)
		return control.Request{ID: command + "/" + t.Name(), CommandID: command, Input: raw,
			Caller: control.Caller{Kind: control.AgentCaller, AgentID: agent.ID, RunID: run.ID}}
	}
	// approval is what the gateway asks before it runs the command.
	approval := func(in control.Request) (*control.ApprovalRequired, error) {
		descriptor, err := a.staticControlDescriptor(in)
		if err != nil {
			return nil, err
		}
		approval := control.NewApproval(in, descriptor)
		return approval, a.describeControlGit(ctx, approval)
	}
	execute := func(in control.Request) control.Result {
		t.Helper()
		work, _, ok := a.prepareControlGit(in, coreprotocol.Owner{ClientID: "agent", Epoch: 1})
		if !ok {
			t.Fatal("no route for", in.CommandID)
		}
		return work(ctx)
	}

	commit := request("git.commit", controlGitInput{Message: "Add mine", Paths: []string{"mine.txt"}})
	push := request("git.push", struct{}{})
	decide(setting.AgentGitNever, setting.AgentGitNever)
	for _, in := range []control.Request{commit, push} {
		if _, err := approval(in); err == nil || !strings.Contains(err.Error(), "do not let agents") || !strings.Contains(err.Error(), "tell the user") {
			t.Fatalf("%s with Never: %v", in.CommandID, err)
		}
	}

	decide(setting.AgentGitUsual, setting.AgentGitAsk)
	asked, err := approval(commit)
	if err != nil || asked.Descriptor.PersonDecides {
		t.Fatalf("a commit as usual: %+v, %v", asked, err)
	}
	if want := (control.ApprovalPrompt{Operation: "Commit", Question: "Commit 1 file to " + branch + "?", Subject: "Add mine", Reason: "mine.txt"}); asked.Prompt != want {
		t.Fatalf("the person reads %+v, want %+v", asked.Prompt, want)
	}
	if _, ok := asked.Authorized(asked.CapabilityApprovalContextFor(ctx, "yolo")); !ok {
		t.Fatal("YOLO cannot allow a commit as usual")
	}
	out := execute(commit)
	if out.Fault != nil || !strings.Contains(string(out.Output), `"files":["mine.txt"]`) {
		t.Fatalf("the commit gave %s, %v", out.Output, out.Fault)
	}
	if status, err := a.ws.Git.Snapshot(ctx); err != nil || strings.Join(status.StagedPaths(), " ") != "theirs.txt" {
		t.Fatalf("the person's staged file: %v, %v", status.StagedPaths(), err)
	}

	asked, err = approval(push)
	if err != nil || !asked.Descriptor.PersonDecides || !strings.Contains(asked.Prompt.Question, "Push the new branch") || !strings.Contains(asked.Prompt.Subject, "Add mine") {
		t.Fatalf("a push with Ask me: %+v, %v", asked, err)
	}
	for _, origin := range []string{"yolo", "reviewer"} {
		if _, ok := asked.Authorized(asked.CapabilityApprovalContextFor(ctx, origin)); ok {
			t.Fatalf("%s answered for the person", origin)
		}
	}
	if _, ok := asked.Authorized(asked.CapabilityApprovalContext(ctx)); !ok {
		t.Fatal("the person's own answer does not count")
	}
	if out := execute(push); out.Fault != nil {
		t.Fatal(out.Fault)
	}
	testgit.Must(t, origin, "rev-parse", "--verify", "refs/heads/"+branch)
	if _, err := approval(push); err == nil || !strings.Contains(err.Error(), "nothing to push") {
		t.Fatalf("a second push asks the person: %v", err)
	}

	// A file outside, Git's own files, and a client that cannot ask.
	for _, path := range []string{filepath.Join(filepath.Dir(root), "other.txt"), ".git/config"} {
		if _, err := approval(request("git.commit", controlGitInput{Message: "x", Paths: []string{path}})); err == nil {
			t.Fatalf("%s is allowed", path)
		}
	}
	external := push
	external.Caller = control.Caller{Kind: control.ExternalCaller}
	if _, err := a.staticControlDescriptor(external); err == nil || !strings.Contains(err.Error(), "cannot ask") {
		t.Fatalf("an external client with Ask me: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "theirs.txt")); errors.Is(err, os.ErrNotExist) {
		t.Fatal("the person's file is gone")
	}
}
