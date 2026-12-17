package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"crude/agent/hostshell"
	"crude/agent/prompt"
	"crude/app/internal/corefiles"
	"crude/app/internal/sshclient"
	"crude/app/internal/winaccess"

	tea "charm.land/bubbletea/v2"
	"github.com/gofrs/flock"

	"crude/assets"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/core/remoteconn"
	"crude/core/shellport/remote"
	"crude/internal/clientstate"
	"crude/internal/elevation"
	"crude/internal/metrics"
	"crude/internal/perfdata"
	"crude/internal/retry"
	"crude/tui"
	"crude/tui/dataupdate"
	"crude/tui/desktopnotify"
	"crude/tui/fileicons"
	"crude/tui/imagepreview"
	"crude/tui/pdfdoc"
	startuptui "crude/tui/startup"
	"crude/tui/viewmodel"
	"crude/types/usertext"
	"crude/workspace"
)

// ErrClientProfileBusy is a safe refusal, never permission to displace a shell.
var ErrClientProfileBusy = errors.New("private client profile is already in use")

var ErrInvocationConfiguration = errors.New("invalid invocation configuration")

func validateConnectedInvocation(flags CLIFlags) error {
	if flags.extraPaths || flags.Path != "" && (flags.Workspace != "" || flags.Core || flags.CoreStatus || flags.CoreStop || flags.CoreStdio || flags.Server || flags.MCP || flags.ListSessions || flags.DeleteSession != "") {
		return fmt.Errorf("%w: give one file or folder path for the editor, without --workspace or administration flags", ErrInvocationConfiguration)
	}
	if flags.SSHHost == "" && (flags.SSHUser != "" || flags.SSHPort != 0 || flags.SSHIdentity != "") {
		return fmt.Errorf("%w: --ssh-user/--ssh-port/--ssh-identity require --ssh", ErrInvocationConfiguration)
	}
	if flags.SSHHost != "" {
		if flags.Workspace == "" || strings.ContainsAny(flags.Workspace, "\x00\r\n") {
			return fmt.Errorf("%w: --ssh requires an explicit --workspace remote path", ErrInvocationConfiguration)
		}
		if flags.Core || flags.CoreStdio || flags.CoreStatus || flags.CoreStop || flags.Server || flags.ListSessions || flags.DeleteSession != "" {
			return fmt.Errorf("%w: SSH attach cannot be combined with local core/session administration", ErrInvocationConfiguration)
		}
	}
	if flags.APIKey != "" && flags.Account == "" {
		return fmt.Errorf("%w: --key requires --account", ErrInvocationConfiguration)
	}
	return nil
}

func invocationRoot(flags CLIFlags) (string, error) {
	if err := validateConnectedInvocation(flags); err != nil {
		return "", err
	}
	if flags.SSHHost != "" {
		return flags.Workspace, nil
	}
	if flags.Path != "" {
		path, err := filepath.Abs(flags.Path)
		if err == nil && (os.IsPathSeparator(flags.Path[len(flags.Path)-1]) || filepath.Base(flags.Path) == "." || filepath.Base(flags.Path) == "..") && !os.IsPathSeparator(path[len(path)-1]) {
			path += string(os.PathSeparator)
		}
		return path, err
	}
	if flags.Workspace != "" {
		return filepath.Abs(flags.Workspace)
	}
	return os.Getwd()
}

func invocationSelection(flags CLIFlags) workspace.InvocationSelection {
	return workspace.InvocationSelection{AccountID: flags.Account, Model: flags.Model,
		ProviderID: flags.Provider, APIKey: flags.APIKey, Instructions: flags.SystemPrompt}
}

func shellDialer(home string, flags CLIFlags) remote.Dialer {
	if flags.CoreHandover != "" {
		return newCoreRestartDialer(home, flags.CoreHandover)
	}
	if flags.SSHHost == "" && isFallbackShell() {
		// A fallback shell only joins the core it was opened for.
		return func(ctx context.Context, clientID string) (*coreclient.Client, error) {
			return dialCore(ctx, DataDir(home), clientID)
		}
	}
	if flags.SSHHost == "" {
		// The shell shows a data update itself, so it does not wait for one.
		return func(ctx context.Context, clientID string) (*coreclient.Client, error) {
			return connectCore(ctx, home, clientID)
		}
	}
	options := corewire.SSHOptions{Host: flags.SSHHost, User: flags.SSHUser, Port: flags.SSHPort, IdentityFile: flags.SSHIdentity}
	return sshclient.Dialer(options)
}

func draftNamespace(flags CLIFlags, workspaceID string) string {
	if flags.SSHHost == "" {
		return workspaceID
	}
	return fmt.Sprintf("ssh-%x:%s", sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%d", flags.SSHHost, flags.SSHUser, flags.SSHPort)), workspaceID)
}

func shellClientID(profile, namespace string) string {
	return fmt.Sprintf("shell-%x", sha256.Sum256([]byte(profile+"\x00"+namespace)))
}

func defaultClientProfile(localSelection bool) (string, error) {
	host, err := os.Hostname()
	if err != nil {
		return "", err
	}
	identity := ""
	if pane := os.Getenv("TMUX_PANE"); pane != "" {
		identity = "tmux:" + os.Getenv("TMUX") + ":" + pane
	} else {
		for _, name := range []string{"TERM_SESSION_ID", "WT_SESSION", "SSH_TTY"} {
			if value := os.Getenv(name); value != "" {
				identity = name + ":" + value
				break
			}
		}
	}
	if identity == "" {
		// tty observes the actual input terminal, not TERM or a process ID.
		cmd := exec.Command("tty")
		cmd.Stdin = os.Stdin
		if output, err := cmd.Output(); err == nil {
			identity = strings.TrimSpace(string(output))
		}
	}
	if identity == "" && localSelection {
		// Explorer can start the system console without a terminal ID or
		// a tty program. The profile store is already private to this user.
		identity = "desktop"
	}
	if identity == "" {
		return "", errors.New("cannot identify a stable terminal profile; specify --client-profile NAME")
	}
	return fmt.Sprintf("terminal-%x", sha256.Sum256([]byte(host+":"+identity))), nil
}

type shellDraftProfile struct {
	store      *clientstate.Store
	attachment clientstate.Attachment
	lock       *flock.Flock
}

// A local file or folder launch can share its inherited terminal ID with
// another window. Claim the first free durable slot with the same OS lock
// as every other shell. Named profiles and restart destinations are exact.
func openInvocationProfile(home, profile string, flags CLIFlags) (*shellDraftProfile, error) {
	if profile != "" {
		return openShellDraftProfile(home, profile)
	}
	localSelection := flags.Path != "" && flags.SSHHost == "" && flags.CoreHandover == "" && flags.WebShell == ""
	base, err := defaultClientProfile(localSelection)
	if err != nil {
		return nil, err
	}
	drafts, err := openShellDraftProfile(home, base)
	for slot := 2; localSelection && errors.Is(err, ErrClientProfileBusy); slot++ {
		drafts, err = openShellDraftProfile(home, fmt.Sprintf("%s-window-%d", base, slot))
	}
	return drafts, err
}

func openShellDraftProfile(home, profile string) (*shellDraftProfile, error) {
	if profile == "" || strings.TrimSpace(profile) != profile || len(profile) > clientstate.MaxIDBytes || strings.ContainsAny(profile, "\x00\r\n\t") {
		return nil, clientstate.ErrInvalid
	}
	dir := filepath.Join(DataDir(home), "client-profile-locks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(dir, fmt.Sprintf("%x.lock", sha256.Sum256([]byte(profile)))))
	locked, err := lock.TryLock()
	if err != nil {
		return nil, err
	}
	if !locked {
		return nil, fmt.Errorf("%w: %q; choose another --client-profile", ErrClientProfileBusy, profile)
	}
	path := filepath.Join(DataDir(home), "client-state.db")
	store, err := clientstate.Open(path)
	if err != nil {
		_ = lock.Unlock()
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	attachment, err := store.Acquire(ctx, profile, clientstate.AcquireOptions{})
	if errors.Is(err, clientstate.ErrAttached) {
		// This OS lock excludes another running owner. Only now observe the
		// authoritative crash-left epoch and request its exact CAS takeover.
		state, inspectErr := store.Profile(ctx, profile)
		err = inspectErr
		if err == nil {
			attachment, err = store.Acquire(ctx, profile, clientstate.AcquireOptions{Takeover: true, ExpectedEpoch: state.Epoch})
		}
	}
	if err != nil {
		_ = store.Close()
		_ = lock.Unlock()
		return nil, err
	}
	return &shellDraftProfile{store: store, attachment: attachment, lock: lock}, nil
}

func (p *shellDraftProfile) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := p.store.Release(ctx, p.attachment.ClientID, p.attachment.Epoch)
	return errors.Join(err, p.store.Close(), p.lock.Unlock())
}

type coreRestartExit struct {
	host *coreRestartHost
	id   string
	// updateProgram and updateSession reopen this window after an update
	// restart.
	updateProgram, updateSession, updateRoot, updateProfile string
}

func runConnectedShell(home, root, resumeID, profile string, flags CLIFlags) error {
	// A window that an update restart opened waits for the older core.
	if os.Getenv(updateRestartEnv) != "" {
		flags.olderCoreRestarting = true
		_ = os.Unsetenv(updateRestartEnv)
	}
	// The icon font is a fact of this terminal, local even when the core is
	// remote. Read it before starting the UI, not on the first frame.
	if flags.olderCoreRestarting && flags.SSHHost == "" {
		fmt.Fprintln(shellMessageOutput(), "Waiting for the updated Crude to start…")
	}
	fileicons.Warm()
	// Overlap compilation with core connection and startup, not the user's
	// first click. This process-wide renderer sees no workspace or document.
	warmCtx, stopWarm := context.WithCancel(context.Background())
	warmed := make(chan struct{})
	go func() {
		defer close(warmed)
		_ = imagepreview.WarmSVG(warmCtx, svgCacheDirectory(home))
	}()
	// The PDF reader compiles when the first PDF opens; its cache makes
	// later runs start at once.
	pdfdoc.SetCacheDir(compiledCacheDirectory(home, "pdf-cache"))
	defer func() { stopWarm(); <-warmed }()
	for attempt := 0; ; attempt++ {
		var next coreRestartExit
		err := runConnectedShellAttachment(home, root, resumeID, profile, flags, &next)
		var busy *olderCoreBusy
		if errors.As(err, &busy) && attempt < 3 {
			code, runErr := runFallbackShell(home, busy)
			if runErr != nil {
				return runErr
			}
			if code == fallbackRelaunchExit {
				// The older core restarted for an update: open this version.
				flags.olderCoreRestarting = true
				continue
			}
			if code != 0 {
				return &relaunchExit{code: code}
			}
			return nil
		}
		if err != nil {
			return err
		}
		if next.updateProgram != "" {
			flags.Workspace, flags.ClientProfile = next.updateRoot, next.updateProfile
			return reopenUpdated(home, next.updateProgram, next.updateSession, flags)
		}
		if next.host == nil || next.id == "" {
			return nil
		}
		// The attachment function has returned through all close/flush barriers.
		// This foreground application process survives the core it is replacing.
		return next.host.RunReady(context.Background(), next.id)
	}
}

// The compiled module is executable. Never load a cache on an elevated
// process or from a shared, linked or foreign-owned profile.
func svgCacheDirectory(home string) string { return compiledCacheDirectory(home, "svg-cache") }

// compiledCacheDirectory is the private folder name in Crude's data folder
// for WebAssembly code that wazero compiled, or "" where none is safe.
func compiledCacheDirectory(home, name string) string {
	dir := filepath.Join(DataDir(home), name)
	if elevation.Elevated() || restartPrivateDirs(home, dir) != nil {
		return ""
	}
	if err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return corefiles.ValidatePath(path, entry.IsDir())
	}); err != nil {
		return ""
	}
	return dir
}

func runConnectedShellAttachment(home, root, resumeID, profile string, flags CLIFlags, next *coreRestartExit) (result error) {
	if err := validateConnectedInvocation(flags); err != nil {
		return err
	}
	drafts, err := openInvocationProfile(home, profile, flags)
	for winaccess.Retry(DataDir(home), err) {
		drafts, err = openInvocationProfile(home, profile, flags)
	}
	if err != nil {
		return fmt.Errorf("open private composer profile: %w", err)
	}
	defer func() { result = errors.Join(result, drafts.Close()) }()
	profile = drafts.attachment.ClientID
	lg, err := openShellLog(home)
	for winaccess.Retry(DataDir(home), err) {
		lg, err = openShellLog(home)
	}
	if err != nil {
		return fmt.Errorf("open the shell log in %s: %w", LogDir(home), err)
	}
	defer func() {
		logProcessEnd(lg, result)
		_ = lg.Close()
	}()
	ctx := context.Background()
	namespace := draftNamespace(flags, "")
	dial := shellDialer(home, flags)
	localStartup := flags.SSHHost == "" && flags.CoreHandover == "" && !isFallbackShell() && flags.webShell == nil
	// A shell hosted for a browser runs its pages on the browser's terminal.
	var pageOptions []tea.ProgramOption
	if hosted := flags.webShell; hosted != nil {
		ctx = hosted.terminal.Context
		pageOptions = hosted.terminal.ProgramOptions()
		dial = func(ctx context.Context, id string) (*coreclient.Client, error) {
			return coreclient.DialDevice(ctx, localCarrier(DataDir(home)), id, hosted.device)
		}
	}
	var reportCoreWait atomic.Bool
	if localStartup {
		reportCoreWait.Store(true)
		dial = func(ctx context.Context, id string) (*coreclient.Client, error) {
			start := time.Now()
			var last time.Time
			return connectCoreWaiting(ctx, home, id, func() {
				if !reportCoreWait.Load() || time.Since(last) < 10*time.Second {
					return
				}
				if last.IsZero() {
					lg.Info("CORE", "waiting_for_previous_owner")
					fmt.Fprintln(shellMessageOutput(), "Waiting for the previous Crude process to finish. It still holds the profile lock.")
					fmt.Fprintln(shellMessageOutput(), "Press Ctrl+C to cancel this launch. Crude will not force the other process to stop.")
				} else {
					fmt.Fprintf(shellMessageOutput(), "The profile is still locked after %s. See %s.\n", time.Since(start).Round(time.Second), CoreLogPath(home))
				}
				last = time.Now()
			})
		}
	}
	var navigation *remote.StartupClient
	updateShown := false
	var olderSince time.Time
	var blocker string
	launchCtx := ctx
	var stopInterrupts context.CancelFunc
	if localStartup {
		// A launcher may have ignored Ctrl+C before starting this process.
		// Own the interrupt only during connection, never in the editor.
		launchCtx, stopInterrupts = signal.NotifyContext(ctx, os.Interrupt)
		defer stopInterrupts()
	}
	connectCtx := launchCtx
	if localStartup && flags.olderCoreRestarting {
		// One deadline covers all dials, handovers, owner waits and retries.
		// It does not own the connected shell or a separate data update.
		var cancel context.CancelFunc
		connectCtx, cancel = context.WithTimeout(launchCtx, olderCoreWait)
		defer cancel()
	}
	for {
		opts := remote.Options{Root: root, Logger: lg, Dial: dial, Namespace: namespace, ClientID: shellClientID(drafts.attachment.ClientID, namespace)}
		if localStartup {
			// Local connection owns separate dial, owner-release and launch
			// deadlines. Do not cut the owner wait off at the remote deadline.
			navigation, err = remote.ConnectStartup(connectCtx, opts)
			if launchCtx.Err() != nil {
				break
			}
			if winaccess.Retry(DataDir(home), err) {
				continue
			}
		} else {
			connectCtx, connectCancel := context.WithTimeout(ctx, 30*time.Second)
			navigation, err = remote.ConnectStartup(connectCtx, opts)
			connectCancel()
		}
		if refused := (*coreHandoverRefusal)(nil); flags.SSHHost == "" && errors.As(err, &refused) {
			// An older core did not stop. Wait while it closes; else open it.
			if olderSince.IsZero() {
				olderSince = time.Now()
			}
			if blocker != refused.Error() {
				blocker = refused.Error()
				lg.Info("UPDATE", "older_core_refused_stop", "reason", refused.Error(), "restarting", flags.olderCoreRestarting)
				fmt.Fprintln(shellMessageOutput(), blocker)
			}
			wait := olderCoreWaitFor(refused.Error(), flags.olderCoreRestarting)
			if time.Since(olderSince) < wait {
				if time.Since(olderSince) < time.Second {
					fmt.Fprintf(shellMessageOutput(), "Retrying for up to %s before opening the running version. Press Ctrl+C to cancel.\n", wait)
				}
				if retry.Wait(connectCtx, time.Second) == nil {
					continue
				}
				break
			}
			if owner, ownerErr := readCoreOwner(home); ownerErr == nil && owner == refused.owner && !isFallbackShell() {
				lg.Info("UPDATE", "fallback_shell", "image", owner.Executable)
				return &olderCoreBusy{image: owner.Executable, profile: profile, cause: err}
			}
			break
		}
		if localStartup && err != nil && restartedForUpdate(connectCtx, flags, err) {
			// The older core is closing while this window opens: a connection
			// can end mid-handshake, or the core can end before its stop
			// helper reaches it. Each try waits for the old core's lifetime
			// lock first, so trying again cannot replace a running core.
			lg.Info("UPDATE", "restart_connect_retry", "error", err.Error())
			if blocker == "" {
				blocker = "Crude lost the connection during restart. Retrying. Press Ctrl+C to cancel."
				fmt.Fprintln(shellMessageOutput(), blocker)
			}
			if retry.Wait(connectCtx, time.Second) == nil {
				continue
			}
			break
		}
		if !coreclient.IsCoreUpdating(err) {
			break
		}
		// The core updates saved data before it serves sessions. Show it,
		// then connect again.
		connectCtx = launchCtx
		flags.olderCoreRestarting = false
		carrier := localCarrier(DataDir(home))
		if flags.SSHHost != "" {
			carrier = sshclient.Carrier(corewire.SSHOptions{Host: flags.SSHHost, User: flags.SSHUser, Port: flags.SSHPort, IdentityFile: flags.SSHIdentity})
		}
		proceed, shown, updateErr := followDataUpdate(ctx, carrier, shellClientID(drafts.attachment.ClientID, namespace+"\x00update"))
		if updateErr != nil {
			return fmt.Errorf("show the data update: %w", updateErr)
		}
		updateShown = updateShown || shown
		if !proceed {
			return nil
		}
	}
	reportCoreWait.Store(false)
	if stopInterrupts != nil {
		if launchCtx.Err() != nil {
			if navigation != nil {
				_ = navigation.Close()
			}
			fmt.Fprintln(shellMessageOutput(), "Launch cancelled.")
			return nil
		}
		stopInterrupts()
	}
	if err != nil {
		if errors.Is(connectCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%w See %s: %w", usertext.InputError("Crude did not restart in time. Start Crude again."), CoreLogPath(home), err)
		}
		return fmt.Errorf("connect core: %w", err)
	}
	defer func() { result = errors.Join(result, navigation.Close()) }()
	inspectCtx, inspectCancel := context.WithTimeout(ctx, 15*time.Second)
	explicit := flags.Workspace != "" || flags.Path != ""
	selection, err := navigation.InspectLaunch(inspectCtx, coreprotocol.StartupInspectRequest{Root: root, Explicit: explicit, AllowFile: flags.Path != "", TakeDataUpdate: true})
	inspectCancel()
	if err != nil {
		return fmt.Errorf("inspect launch folder: %w", err)
	}
	if selection.DataUpdate != nil && !updateShown {
		choice, err := dataupdate.Run(ctx, *selection.DataUpdate, nil, nil, pageOptions...)
		if err != nil {
			return err
		}
		if choice != dataupdate.Continue {
			return nil
		}
	}
	selection.DataUpdate = nil
	entry := coreprotocol.EntryIntent{Explicit: explicit}
	if flags.CoreHandover != "" {
		entry = flags.handoverEntry
	}
	selectedRoot, ws, startupIssues, err := attachStartupSelection(ctx, root, flags.CoreHandover != "", entry, selection,
		func(ctx context.Context, initial coreprotocol.StartupSnapshot) (startuptui.Selection, error) {
			selected, err := startuptui.Run(ctx, navigation, initial, pageOptions...)
			if err == nil && selected.Root != "" && selected.Root != initial.Root {
				resumeID = ""
			}
			return selected, err
		}, func(ctx context.Context, root string, entry coreprotocol.EntryIntent) (*remote.Workspace, error) {
			attachCtx, attachCancel := context.WithTimeout(ctx, 30*time.Second)
			defer attachCancel()
			if !entry.FileOnly {
				selection.FilePath = ""
			}
			return navigation.AttachWorkspace(attachCtx, root, entry)
		})
	if err != nil {
		return err
	}
	if ws == nil {
		return nil
	}
	root = selectedRoot
	defer func() { result = errors.Join(result, ws.Close()) }()
	if err := navigation.Close(); err != nil {
		// The detached navigation session owns no workspace resources. Its
		// close receipt can be lost even when the new attachment is ready.
		// The user has nothing to do. Keep the workspace open and log the
		// unconfirmed cleanup for diagnosis.
		lg.Warn("CORE", "startup_connection_close_unconfirmed", "error", err.Error())
	}
	ws.AddStartupIssues(startupIssues)
	ws.ConfigureInvocation(invocationSelection(flags))
	manager, err := newRemoteBackendManager(home, profile, lg)
	if err != nil {
		return fmt.Errorf("open client connection store: %w", err)
	}
	manager.ssh = func(c remoteconn.Connection) remote.Dialer {
		return sshclient.Dialer(corewire.SSHOptions{Host: c.Host, User: c.User, Port: c.Port, IdentityFile: c.IdentityFile})
	}
	backend, err := rememberInitialBackend(ctx, manager, flags)
	if err != nil {
		return fmt.Errorf("remember connected backend: %w", err)
	}
	if err = manager.RecordUse(ctx, backend, root); err != nil {
		return fmt.Errorf("remember connected workspace: %w", err)
	}
	metrics.Start("shell")
	defer perfdata.RecordArchive(perfdata.ArchivePath(home), "shell", func(err error) {
		lg.Warn("PERFORMANCE", "history_write_failed", "error", err.Error())
	})()
	// Desktop notifications are this shell's effect on this computer's
	// desktop. The core elects one shell per workspace to show them.
	// A hosted shell shows them on the browser that views it instead.
	var notifier viewmodel.DesktopNotifier
	if flags.webShell != nil {
		notifier = flags.webShell.notifier
	} else {
		desktop := desktopnotify.Start(desktopnotify.Identity{AppID: "Crude", Name: "Crude", IconPNG: assets.IconPNG, Dir: filepath.Join(DataDir(home), "notifications")})
		defer desktop.Close()
		notifier = desktop
	}
	options := []tui.StartOption{
		tui.WithWorkspaceEntry(selection.FilePath, selection.FileMissing), tui.WithComposerDrafts(drafts.store, drafts.attachment, ws.DraftWorkspaceID()), tui.WithRemoteManager(manager, backend),
		tui.WithDesktopNotifications(notifier),
		// Only a window on the core's computer can reopen its program.
		tui.WithUpdateRelaunch(flags.SSHHost == "" && flags.webShell == nil),
		tui.WithDiagnosticsReport(func(ctx context.Context) (string, error) {
			status := ws.BackendStatus()
			return WriteDiagnosticsReport(ctx, home, &DiagnosticsShell{Log: lg, Attachment: firstNonEmpty(status.Carrier, "an unknown"), CoreVersion: status.CoreVersion})
		}),
	}
	if context := prompt.CommandExamples(hostshell.Invocation()); context != "" {
		options = append(options, tui.WithCommandExampleContext(context))
	}
	if flags.webShell != nil {
		options = append(options, tui.WithTerminal(flags.webShell.terminal))
	}
	var restart *coreRestartHost
	if flags.SSHHost == "" && flags.webShell == nil {
		if flags.CoreHandover != "" {
			restart, err = newCoreRestartHostFromManifest(home, root, profile, ws.ControlIdentity(), ws, flags.CoreHandover)
		} else {
			restart, err = newCoreRestartHost(home, root, profile, ws.ControlIdentity(), ws)
		}
		if err != nil {
			if flags.CoreHandover != "" {
				return fmt.Errorf("prepare local checkpoint handover: %w", err)
			}
			// Optional automation storage must not prevent an otherwise usable
			// IDE from opening. Its control surface remains explicitly unavailable.
			lg.Warn("CORE", "checkpoint_restart_unavailable", "error", err.Error())
			restart = nil
		}
		if restart != nil {
			options = append(options, tui.WithCoreRestart(restart))
		}
	}
	terminal, err := tui.Start(ws, providerPresets(), nil, lg, options...)
	if err != nil {
		return fmt.Errorf("start terminal UI: %w", err)
	}
	if resumeID == "last" || resumeID == "true" {
		metas := ws.ListSessions()
		if len(metas) == 0 {
			terminal.ShowOperationIssue(resumeStartupIssue(resumeID, errors.New("no sessions found to resume")))
			resumeID = ""
		} else {
			resumeID = metas[0].ID
		}
	}
	if resumeID != "" {
		terminal.ResumeStartupSession(resumeID)
	}
	terminal.Wait() // Includes the draft flush barrier before profile release.
	if id := terminal.CoreRestartOperationID(); id != "" {
		next.host, next.id = restart, id
	}
	if program, session, currentRoot, ok := terminal.UpdateRelaunch(); ok {
		next.updateProgram, next.updateSession, next.updateRoot, next.updateProfile = program, session, currentRoot, profile
	}
	return nil
}

// CLI SSH is already authenticated and attached when it reaches the connection
// catalog. It records that exact authority, not an untested editor draft.
func rememberInitialBackend(ctx context.Context, manager *remoteBackendManager, flags CLIFlags) (string, error) {
	if flags.SSHHost == "" {
		return remoteconn.Local, nil
	}
	identity := fmt.Sprintf("%s\x00%s\x00%d\x00%s", flags.SSHHost, flags.SSHUser, flags.SSHPort, flags.SSHIdentity)
	id := fmt.Sprintf("ssh-%x", sha256.Sum256([]byte(identity)))
	snapshot, err := manager.Snapshot(ctx)
	if err != nil {
		return "", err
	}
	for _, c := range snapshot.Connections {
		if c.Kind == "ssh" && c.Host == flags.SSHHost && c.User == flags.SSHUser && c.Port == flags.SSHPort && c.IdentityFile == flags.SSHIdentity {
			return c.ID, nil
		}
	}
	return id, manager.store.Save(ctx, remoteconn.Connection{ID: id, Name: flags.SSHHost, Kind: "ssh", Host: flags.SSHHost, User: flags.SSHUser, Port: flags.SSHPort, IdentityFile: flags.SSHIdentity})
}

// followDataUpdate shows the core's data update until it finishes. A clean
// update that finishes within a moment shows nothing. It reports false when
// the user closed the window; the core keeps updating.
func followDataUpdate(ctx context.Context, carrier coreclient.Dialer, clientID string) (bool, bool, error) {
	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	feed := make(chan dataupdate.Status, 1)
	go func() {
		defer close(feed)
		deliver := func(s dataupdate.Status) bool {
			select {
			case feed <- s:
				return true
			case <-watchCtx.Done():
				return false
			}
		}
		err := coreclient.WatchDataUpdate(watchCtx, carrier, clientID, false, func(u coreprotocol.DataUpdate) {
			deliver(dataupdate.Status{Update: u})
		})
		if err != nil && watchCtx.Err() == nil {
			deliver(dataupdate.Status{Err: err})
		}
	}()
	first := coreprotocol.DataUpdate{Phase: coreprotocol.DataUpdateChecking}
	settle := time.NewTimer(400 * time.Millisecond)
	defer settle.Stop()
wait:
	for {
		select {
		case s, ok := <-feed:
			if !ok || s.Err != nil {
				// The update phase ended before a final status; connect again.
				return true, false, nil
			}
			first = s.Update
			if first.Final && first.Quiet() {
				return true, false, nil
			}
			if first.Phase != coreprotocol.DataUpdateChecking {
				break wait
			}
		case <-settle.C:
			break wait
		case <-ctx.Done():
			return false, false, ctx.Err()
		}
	}
	retry := func() {
		go func() {
			retryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			_ = coreclient.WatchDataUpdate(retryCtx, carrier, clientID, true, func(coreprotocol.DataUpdate) { cancel() })
		}()
	}
	result, err := dataupdate.Run(ctx, first, feed, retry)
	if err != nil {
		return false, true, err
	}
	return result == dataupdate.Continue, true, nil
}
