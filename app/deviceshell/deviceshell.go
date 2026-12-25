// Package deviceshell runs the whole Crude shell inside the browser that
// shows it. It draws on the page's terminal through the same stream as a
// shell that the core hosts, and it reaches the core over the device's own
// end-to-end link, as a desktop shell reaches another computer. So a scroll,
// a menu or a key never waits for the network.
package deviceshell

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"crude/app/shellstart"
	"crude/app/webshell"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/remotelink"
	"crude/core/shellport/remote"
	"crude/internal/clientstate"
	"crude/internal/metrics"
	"crude/internal/retry"
	"crude/tui"
	startuptui "crude/tui/startup"
	"crude/workspace"
)

// Config is what a device shell needs from the page.
type Config struct {
	// Device is the paired device's ID. It names the private profile.
	Device string
	// Resume opens the workspace that was used last, for a shell that goes on
	// where another one stopped.
	Resume bool
	// Dial opens a session with the core over the device's link.
	Dial remote.Dialer
	// StateDir holds this device's drafts and view state.
	StateDir string
	// MoveClock moves the shell's clock. The times on the screen are the
	// core's, and the clock of a phone is often minutes away from them.
	MoveClock func(time.Duration)
	Env       []string
	Logger    workspace.Logger
}

// attachRoot stands for the core's own first folder until the core names it.
// An attachment identity needs a root before the first answer.
const attachRoot = "/"

// lastRootFile names the folder that this device opened last. A connection is
// made for one folder: with the right one it also opens the workspace, and the
// device needs no second connection. That saves seconds on mobile data.
const lastRootFile = "last-folder"

const (
	connectTime = 30 * time.Second
	inspectTime = 15 * time.Second
	attachTime  = 2 * time.Minute
)

// errDropped is what the choice of a workspace says after attachTime.
var errDropped = errors.New("The connection dropped. Try again.") //nolint:staticcheck // shown to the person as a sentence

// Run runs a shell on the terminal stream in and out until the person quits
// or the stream ends.
func Run(ctx context.Context, config Config, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	host, err := webshell.Open(ctx, in, out, config.Env)
	if err != nil {
		return err
	}
	pumped := make(chan struct{})
	go func() {
		defer close(pumped)
		_ = host.Pump()
		cancel()
	}()
	err = run(ctx, config, host)
	if ctx.Err() != nil {
		<-pumped
		return ctx.Err()
	}
	return errors.Join(err, host.End(err))
}

func run(ctx context.Context, config Config, host *webshell.Host) (result error) {
	began := time.Now()
	reached := func(step string) {
		config.Logger.Info("START", step, "ms", time.Since(began).Milliseconds())
	}
	store, attachment, err := clientstate.OpenProfile(ctx, filepath.Join(config.StateDir, "client-state.db"), "page-"+config.Device)
	if err != nil {
		return fmt.Errorf("open the drafts on this device: %w", err)
	}
	defer func() {
		release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		result = errors.Join(result, store.Release(release, attachment.ClientID, attachment.Epoch), store.Close())
	}()

	reached("drafts_open")
	clientID := fmt.Sprintf("shell-%x", sha256.Sum256([]byte(attachment.ClientID+"\x00")))
	last := filepath.Join(config.StateDir, lastRootFile)
	first := attachRoot
	if saved, err := os.ReadFile(last); err == nil && len(saved) > 0 {
		first = string(saved)
	}
	navigation, err := connect(ctx, remote.Options{Root: first, Logger: config.Logger, Dial: config.Dial, ClientID: clientID})
	if err != nil {
		return fmt.Errorf("connect core: %w", err)
	}
	defer func() { _ = navigation.Close() }()
	if config.MoveClock != nil {
		config.MoveClock(navigation.Client.ClockAhead())
	}
	reached("core_connected")
	inspect, stop := context.WithTimeout(ctx, inspectTime)
	selection, err := navigation.InspectLaunch(inspect, coreprotocol.StartupInspectRequest{})
	stop()
	if err != nil {
		return fmt.Errorf("inspect launch folder: %w", err)
	}
	reached("folder_known")
	if config.Resume {
		shellstart.OpenLast(&selection)
	}
	root, ws, issues, err := shellstart.Attach(ctx, "", false, coreprotocol.EntryIntent{}, selection,
		func(ctx context.Context, initial coreprotocol.StartupSnapshot) (startuptui.Selection, error) {
			return startuptui.Run(ctx, navigation, initial, host.Terminal)
		},
		func(ctx context.Context, root string, entry coreprotocol.EntryIntent) (*remote.Workspace, error) {
			return attachWorkspace(ctx, func(ctx context.Context) (*remote.Workspace, error) {
				return navigation.AttachWorkspace(ctx, root, entry)
			})
		})
	if err != nil || ws == nil {
		return err
	}
	defer func() { result = errors.Join(result, ws.Close()) }()
	reached("workspace_attached")
	if root != first {
		if err := os.WriteFile(last, []byte(root), 0o600); err != nil {
			config.Logger.Warn("START", "last_folder_not_saved", "error", err.Error())
		}
	}
	if err := navigation.Close(); err != nil {
		config.Logger.Warn("CORE", "startup_connection_close_unconfirmed", "error", err.Error())
	}
	ws.AddStartupIssues(issues)
	metrics.Start("shell")
	terminal, err := tui.Start(ws, shellstart.ProviderPresets(), nil, config.Logger,
		tui.WithWorkspaceEntry("", false),
		tui.WithReturnToChat(),
		tui.WithComposerDrafts(store, attachment, ws.DraftWorkspaceID()),
		tui.WithDesktopNotifications(host.Notifier),
		tui.WithUpdateRelaunch(false),
		tui.WithTerminal(host.Terminal))
	if err != nil {
		return fmt.Errorf("start terminal UI: %w", err)
	}
	reached("interface_started")
	terminal.Wait() // Includes the draft flush barrier before profile release.
	return nil
}

// connect waits out a core that updates its saved data, and a link that drops
// while it opens: on mobile data the first attempt often meets a radio that
// still wakes up. A new attempt here takes a moment, a new shell takes
// seconds. An answer that refuses this device ends it at once.
func connect(ctx context.Context, options remote.Options) (*remote.StartupClient, error) {
	deadline := time.Now().Add(connectTime)
	for delay := 150 * time.Millisecond; ; delay = min(2*delay, 3*time.Second) {
		dial, cancel := context.WithDeadline(ctx, deadline)
		navigation, err := remote.ConnectStartup(dial, options)
		cancel()
		switch {
		case err == nil:
			return navigation, nil
		case coreclient.IsCoreUpdating(err):
			delay, deadline = time.Second, time.Now().Add(connectTime)
		case !dropped(err) || time.Now().Add(delay).After(deadline):
			return nil, err
		}
		if err := retry.Wait(ctx, delay); err != nil {
			return nil, err
		}
	}
}

// attachWorkspace opens a workspace over a link that drops while its chats
// arrive. An attachment that got no answer holds nothing: the core ends it with
// its session, so a new one is always safe.
func attachWorkspace(ctx context.Context, attach func(context.Context) (*remote.Workspace, error)) (*remote.Workspace, error) {
	deadline := time.Now().Add(attachTime)
	for delay := 150 * time.Millisecond; ; delay = min(2*delay, 3*time.Second) {
		attempt, stop := context.WithTimeout(ctx, connectTime)
		ws, err := attach(attempt)
		stop()
		if err == nil || !dropped(err) {
			return ws, err
		}
		if time.Now().Add(delay).After(deadline) {
			return nil, errDropped
		}
		if err := retry.Wait(ctx, delay); err != nil {
			return nil, err
		}
	}
}

// dropped reports a link that failed on the way, not an answer of the core.
func dropped(err error) bool {
	// A request whose answer was lost: the core has said so after the link came
	// back, or its last confirmation did not arrive.
	if _, lost := errors.AsType[*coreclient.UncertainError](err); lost {
		return !errors.Is(err, context.Canceled)
	}
	var refused *remotelink.RefusedError
	var fault *coreprotocol.Fault
	return !errors.As(err, &refused) && !errors.As(err, &fault) && !errors.Is(err, remotelink.ErrCoreIdentity) && !errors.Is(err, context.Canceled)
}
