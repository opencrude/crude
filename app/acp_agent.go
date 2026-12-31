package app

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"crude/agent/acpserver"
	"crude/core/coreclient"
	"crude/core/shellport/remote"
	"crude/internal/buildinfo"
)

// acpStartWait is how long a client waits for Crude's core. A start can be slow
// on a busy computer, and a client shows a start that fails as a broken agent.
const acpStartWait = 3 * time.Minute

// NeedsInteractiveConsole is a side-effect-free preflight for main, before
// flag parsing or any console mutation. Invalid route values also stay inert;
// the authoritative parser will report them on stderr.
func NeedsInteractiveConsole(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		switch name {
		case "desktop", "desktop-open":
			return false
		case "version", "help", "h", "acp", "core", "core-status", "core-stop", "core-handover-identity", "web-shell", "web-shell-resume":
			if !hasValue {
				return false
			}
			enabled, err := strconv.ParseBool(value)
			if err != nil || enabled {
				return false
			}
		}
	}
	return true
}

func validateACPInvocation(flags CLIFlags) error {
	if !flags.ACP {
		return nil
	}
	if flags.Core || flags.CoreStatus || flags.CoreStop || flags.CoreHandover != "" || flags.CoreHandoverIdentity || flags.Server || flags.Force || flags.ListSessions || flags.DeleteSession != "" || flags.Resume != "" || flags.ClientProfile != "" || flags.APIKey != "" || flags.Account != "" || flags.Model != "" || flags.Provider != "" || flags.SystemPrompt != "" {
		return errors.New("--acp cannot be combined with interactive session selectors or core/session administration")
	}
	return nil
}

// RunACP serves Crude as an Agent Client Protocol agent on standard input
// and output. It joins the local core, or a remote core through --ssh, as
// an interactive shell does. Standard output belongs to ACP alone.
func RunACP(ctx context.Context, flags CLIFlags) error {
	if !flags.ACP {
		return errors.New("ACP route requires --acp")
	}
	if err := validateACPInvocation(flags); err != nil {
		return err
	}
	if err := validateConnectedInvocation(flags); err != nil {
		return err
	}
	root, err := invocationRoot(flags)
	if err != nil {
		return err
	}
	home, err := buildinfo.Home()
	if err != nil {
		return err
	}
	return acpserver.Serve(ctx, acpserver.Options{
		Root:    root,
		Version: buildinfo.Version,
		Dial:    acpDialer(home, flags),
	}, os.Stdin, os.Stdout)
}

// acpDialer connects as a shell does, but waits while the core updates saved
// data: the first start after an upgrade can be the one of another editor, which
// cannot show the update.
func acpDialer(home string, flags CLIFlags) remote.Dialer {
	dial := shellDialer(home, flags)
	return func(ctx context.Context, id string) (*coreclient.Client, error) {
		return afterDataUpdate(ctx, home, id, func() (*coreclient.Client, error) {
			startup, cancel := context.WithTimeout(ctx, acpStartWait)
			defer cancel()
			return dial(startup, id)
		})
	}
}
