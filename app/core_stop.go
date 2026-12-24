package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/term"

	"crude/core/coreprotocol"
	"crude/tui/corestop"
	"crude/tui/theme"
	"crude/types/usertext"
)

// runningCore is the core that crude --core-stop acts on.
type runningCore struct{ home, generation string }

func (c runningCore) Status(ctx context.Context) (coreprotocol.CoreStatus, error) {
	return CoreStatus(ctx, c.home)
}

func (c runningCore) Stop(ctx context.Context, force bool) (coreprotocol.ShutdownResult, error) {
	return StopCore(ctx, c.home, force)
}

func (c runningCore) Settle(ctx context.Context) error {
	err := settleCoreLifetime(ctx, c.home, c.generation, nil)
	if errors.Is(err, errOwnerReplaced) {
		return nil // it ended, and somebody opened Crude again
	}
	return err
}

func coreStatusCommand(stdout, stderr io.Writer, home string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	status, err := CoreStatus(ctx, home)
	if coreAbsent(err) {
		fmt.Fprintln(stderr, "Crude is not running.")
		return 1
	}
	if err != nil {
		reportCLIFailure(stderr, "Could not read the Crude status", err)
		return 1
	}
	fmt.Fprint(stdout, corestop.Report(status, time.Now()))
	return 0
}

// coreStopCommand stops the running core. A person at a terminal sees what
// runs and decides; a script gets one answer. It returns 0 when the core
// stopped, 2 when it keeps running and 1 when the result is not known.
func coreStopCommand(stderr io.Writer, home string, force bool) int {
	owner, _ := readCoreOwner(home) // a core of an old version has no record
	core := runningCore{home, owner.Generation}
	helper := os.Getenv(expectedCoreOwnerEnv) != ""
	if !helper && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) {
		if coreAbsent(probeCoreEndpoint(context.Background(), home)) {
			fmt.Println("Crude is not running.")
			return 0
		}
		result, err := corestop.Run(context.Background(), core, savedTheme(), force)
		switch {
		case err != nil:
			reportCLIFailure(stderr, "Could not show the stop", err)
			return 1
		case result.Err != nil:
			if detail := usertext.Detail(result.Err); detail != "" {
				fmt.Fprintf(stderr, "Details: %s\n", detail)
			}
			return 1
		case !result.Stopped:
			return 2
		}
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	result, err := core.Stop(ctx, force)
	if coreAbsent(err) && !helper {
		fmt.Println("Crude is not running.")
		return 0
	}
	if err != nil {
		if _, uncertain := errors.AsType[*coreStopOutcomeError](err); uncertain {
			reportCLIFailure(stderr, "", err)
		} else {
			reportCLIFailure(stderr, "Could not stop Crude", err)
		}
		return 1
	}
	if !result.Accepted {
		fmt.Fprintln(stderr, usertext.Sentence(coreMessage(result.Reason)))
		if helper {
			return coreHandoverRefusedExit
		}
		if status, err := core.Status(ctx); err == nil {
			fmt.Fprintln(stderr)
			fmt.Fprint(stderr, corestop.Report(status, time.Now()))
		}
		return 2
	}
	if helper { // the caller waits for the end itself
		fmt.Println("core stopping")
		return 0
	}
	if err := core.Settle(ctx); err != nil {
		fmt.Println("Crude is stopping. It still saves your work.")
		return 0
	}
	fmt.Println("Crude stopped.")
	return 0
}

// savedTheme is the theme of the person's settings, or the default one.
func savedTheme() *theme.Theme {
	config, th := LoadFileConfig(), theme.DefaultDark()
	if config.Theme != nil {
		th = theme.FromPreset(config.Theme.Preset)
	}
	if config.UI != nil {
		th.Tree.Config.UseNerdFont = config.UI.UseNerdFont
	}
	return th
}
