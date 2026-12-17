package app

import "testing"

func TestACPRouteValidation(t *testing.T) {
	for _, flags := range []CLIFlags{
		{ACP: true, Core: true}, {ACP: true, CoreStdio: true}, {ACP: true, CoreStatus: true}, {ACP: true, CoreStop: true},
		{ACP: true, Server: true}, {ACP: true, Force: true}, {ACP: true, ListSessions: true}, {ACP: true, DeleteSession: "one"},
		{ACP: true, Resume: "last"}, {ACP: true, Model: "model"}, {ACP: true, ClientProfile: "one"}, {ACP: true, APIKey: "secret"},
		{ACP: true, Account: "one"}, {ACP: true, Provider: "openai"}, {ACP: true, SystemPrompt: "text"}, {ACP: true, CoreHandoverIdentity: true},
	} {
		if err := validateACPInvocation(flags); err == nil {
			t.Fatalf("invalid route accepted: %#v", flags)
		}
	}
	flags := CLIFlags{ACP: true, SSHHost: "alias", Workspace: "/project"}
	if err := validateACPInvocation(flags); err != nil {
		t.Fatal(err)
	}
	if err := validateConnectedInvocation(flags); err != nil {
		t.Fatal(err)
	}
	if err := validateACPInvocation(CLIFlags{Path: "/project"}); err != nil {
		t.Fatal(err)
	}
}

func TestProtocolRoutesDoNotInitializeConsole(t *testing.T) {
	for _, args := range [][]string{{"--desktop", "install"}, {"--desktop-open", "--core"}, {"--version"}, {"-version=true"}, {"--help"}, {"-h"}, {"--acp"}, {"-acp=true"}, {"--core"}, {"--core-stdio"}, {"--core-status"}, {"--core-stop"}, {"--acp=invalid"}} {
		if NeedsInteractiveConsole(args) {
			t.Fatalf("noninteractive route changes console: %v", args)
		}
	}
	for _, args := range [][]string{nil, {"--acp=false"}, {"--", "--acp"}} {
		if !NeedsInteractiveConsole(args) {
			t.Fatalf("interactive route skipped console: %v", args)
		}
	}
}
