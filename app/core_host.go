package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"crude/internal/damagedsession"
	"crude/workspace/projectstore"

	"crude/app/internal/dataupdate"

	"crude/app/internal/corefiles"

	"crude/app/internal/releaseupdate"
	"crude/internal/buildinfo"

	"crude/agent/harness"
	"crude/agent/mcphost"
	"crude/agent/prompthistory"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/core"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/internal/logger"
	"crude/internal/metrics"
	"crude/internal/perfdata"
	"crude/internal/retry"
	"crude/workspace"
)

// DefaultCoreGrace is how long a core with zero clients and no active work
// stays available for a returning shell before it shuts down.
const DefaultCoreGrace = 60 * time.Second

// CoreOptions configures one per-user core process.
type CoreOptions struct {
	Home string
	// Server keeps the core running with zero clients until an explicit stop.
	Server bool
	Grace  time.Duration
}

// DataDir is the per-user data directory that owns the core endpoint.
func DataDir(home string) string { return filepath.Join(home, buildinfo.DataDir()) }

// errCoreOwned reports that another live core already serves this data directory.
var errCoreOwned = errors.New("another core already serves this data directory")

// RunCore serves the private local endpoint until shutdown. It is the single
// owner of application configuration, accounts, catalogs, prompt history and
// every retained workspace for this user; shells are clients of it.
func RunCore(opts CoreOptions) (result error) {
	if err := initializeCoreSignals(); err != nil {
		return err
	}
	if opts.Home == "" {
		opts.Home, _ = buildinfo.Home()
	}
	if opts.Grace <= 0 {
		opts.Grace = DefaultCoreGrace
	}
	dataDir := DataDir(opts.Home)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	var closing closeLimit
	defer closing.stop() // the last thing this core does
	harness.SetDataDir(dataDir)
	defer harness.Shutdown()
	metrics.Start("core")
	// The core owns Crude's data; the Performance surface reads its disk usage.
	metrics.SetDiskSource(projectstore.NewUsageSampler(dataDir).Usage)

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	lifetime, err := lockCoreLifetime(opts.Home)
	if err != nil {
		return err
	}
	defer func() { _ = lifetime.Close() }()
	// Only the lifetime owner may rotate the core log. A second --core
	// invocation must not move the file still used by the running core.
	lg, err := openCoreLog(opts.Home)
	if err != nil {
		return err
	}
	defer func() {
		logProcessEnd(lg, result)
		_ = lg.Close()
	}()

	listener, err := listenCore(ctx, dataDir)
	if err != nil {
		if errors.Is(err, errCoreOwned) {
			lg.Info("CORE", "already_running")
		}
		return err
	}
	defer func() { _ = listener.Close() }()
	if err := clearSettledCoreOwner(opts.Home); err != nil {
		return err
	}
	owner, err := installCoreOwner(opts.Home)
	if err != nil {
		return err
	}
	defer func() {
		if err := removeCoreOwner(opts.Home, owner.Generation); err != nil {
			lg.Warn("CORE", "owner_release_failed", "error", err.Error())
		}
	}()
	defer perfdata.RecordArchive(perfdata.ArchivePath(opts.Home), "core", func(err error) {
		lg.Warn("PERFORMANCE", "history_write_failed", "error", err.Error())
	})()
	if scope, err := ownScope(ctx); err != nil {
		lg.Warn("CORE", "own_scope_unavailable", "error", err.Error())
	} else if scope != "" {
		lg.Info("CORE", "own_scope", "name", scope)
	}
	go watchMemory(ctx, lg)
	lg.Info("CORE", "listening", "pid", os.Getpid(), "server", opts.Server, "grace", opts.Grace.String())
	endpoint := core.NewHandoffListener(listener)
	defer func() { _ = endpoint.Close() }()
	updated, damage, err := updateCoreData(ctx, dataDir, owner.Generation, opts.Grace, endpoint, lg)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			lg.Info("CORE", "stopped_during_data_update")
			return nil
		}
		return err
	}

	releaseSessions := damage.Protect()
	defer releaseSessions()

	// Application state is resolved by the core, never by an attaching shell.
	prepared := PrepareStartup(CLIFlags{})
	sessionsRoot, _ := session.SessionsRoot()
	application, err := New(Opts{FC: prepared.Config, Home: opts.Home, SessionsRoot: sessionsRoot, StartupIssues: prepared.Issues})
	if err != nil {
		return err
	}
	catalog, catalogErr := provider.OpenModelCatalog(filepath.Join(dataDir, "model-catalog.db"), provider.DefaultModelSources())
	if catalogErr != nil {
		provider.UseModelCatalog(nil)
		lg.Warn("CATALOG", "cache_unavailable", "error", catalogErr.Error())
	} else {
		if err := catalog.PruneCompactionSupport(application.accounts.Snapshot()); err != nil {
			lg.Warn("CATALOG", "compaction_cleanup_failed", "error", err.Error())
		}
		provider.UseModelCatalog(catalog)
		defer func() { _ = catalog.Close() }()
	}

	var issuesOnce sync.Once
	runtime, err := core.New(func(root string) (*workspace.Workspace, error) {
		ws, err := application.newWorkspace(root, lg)
		if err != nil {
			return nil, err
		}
		// Startup issues describe the shared configuration; the first opened
		// workspace surfaces them once rather than every attachment repeating them.
		issuesOnce.Do(func() {
			for _, issue := range application.startupIssues {
				ws.QueueStartupIssue(issue)
			}
		})
		return ws, nil
	}, filepath.Join(dataDir, "core-receipts.db"))
	if err != nil {
		return err
	}
	if err := runtime.SetStartupOwner(application); err != nil {
		_ = runtime.Close()
		return err
	}
	prompts, err := prompthistory.LoadFile(prompthistory.DefaultPath())
	if err != nil {
		lg.Warn("CORE", "history_load_failed", "error", err.Error())
	} else if err := runtime.SetPromptHistory(prompts, prompthistory.DefaultPath()); err != nil {
		lg.Warn("CORE", "history_install_failed", "error", err.Error())
	}
	runtime.SetLogger(lg)
	runtime.SetPDFReader(pdfReader(opts.Home))
	updates := releaseupdate.New(dataDir, LogDir(opts.Home), coreProgram(opts.Home), owner.Generation, lg, application.updateMode, runtime.UpdateChanged)
	runtime.SetUpdateService(updates)
	runtime.RetainDataUpdate(updated)
	runtime.SetLifetimePolicy(opts.Server, opts.Grace, cancel)
	runtime.SetBuildID(BuildID())
	runtime.SetOwnerGeneration(owner.Generation)
	remoteHost, remoteErr := newCoreRemote(ctx, runtime, filepath.Join(dataDir, "remote-access"), application.committedDefaults().Network, lg)
	if remoteHost == nil {
		_ = runtime.Close()
		return remoteErr
	}
	application.remote = remoteHost
	defer remoteHost.Close()
	if remoteErr != nil {
		application.startupIssues = append(application.startupIssues, remoteListenerIssue(remoteErr))
	}

	// The MCP server lets an outside app drive a Crude agent. It joins this
	// core as a client, like a shell does, so it dials the core's own
	// endpoint once the core serves.
	userHome, _ := os.UserHomeDir()
	mcpHost := mcphost.New(mcphost.Options{
		Dial: func(ctx context.Context, id string) (*coreclient.Client, error) {
			startup, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			return dialCore(startup, dataDir, id)
		},
		Home:      userHome,
		StorePath: filepath.Join(dataDir, "mcp-clients.json"),
		Version:   buildinfo.Version,
		Logger:    lg,
	})
	defer mcpHost.Close()
	runtime.SetOutsideServer(mcpHost)
	// A problem shows once; a settings change that keeps it adds no notice.
	mcpProblem := ""
	if err := mcpHost.Configure(application.accounts.Snapshot()); err != nil {
		lg.Warn("MCP", "configure_failed", "error", err.Error())
		application.startupIssues = append(application.startupIssues, mcpServerIssue(err))
		mcpProblem = err.Error()
	}
	configureMCP := func() {
		err := mcpHost.Configure(application.accounts.Snapshot())
		if err == nil {
			mcpProblem = ""
			return
		}
		if err.Error() == mcpProblem {
			return
		}
		mcpProblem = err.Error()
		lg.Warn("MCP", "configure_failed", "error", err.Error())
		for _, ws := range runtime.Workspaces() {
			ws.QueueStartupIssue(mcpServerIssue(err))
		}
	}

	var background sync.WaitGroup
	// One latest-wins worker republishes committed application defaults on each
	// workspace actor. A commit never waits for it, so an actor can never block
	// on itself, and successive commits cannot be applied out of order.
	defaultsChanged := make(chan struct{}, 1)
	fileChanged := make(chan struct{}, 1)
	stopConfigWatch, watchErr := watchFileConfig(func(FileConfig) {
		select {
		case fileChanged <- struct{}{}:
		default:
		}
	})
	if watchErr != nil {
		lg.Warn("CONFIG", "watch_failed", "error", watchErr.Error())
	} else {
		defer stopConfigWatch()
	}
	application.defaultsChanged = func() {
		select {
		case defaultsChanged <- struct{}{}:
		default:
		}
	}
	background.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-fileChanged:
				listenerErr, err := application.reloadFileConfiguration()
				if err != nil {
					lg.Warn("CONFIG", "reload_rejected", "error", err.Error())
					for _, ws := range runtime.Workspaces() {
						ws.QueueStartupIssue(configReloadIssue(err))
					}
					continue
				}
				if listenerErr != nil {
					for _, ws := range runtime.Workspaces() {
						ws.QueueStartupIssue(remoteListenerIssue(listenerErr))
					}
				}
				if err := runtime.ApplyAppDefaults(ctx, application.committedDefaults()); err != nil {
					lg.Warn("CONFIG", "defaults_publish_failed", "error", err.Error())
				}
				configureMCP()
			case <-defaultsChanged:
				settings := application.committedDefaults()
				if err := runtime.ApplyAppDefaults(ctx, settings); err != nil {
					lg.Warn("CORE", "defaults_publish_failed", "error", err.Error())
				}
				configureMCP()
			}
			updates.SettingsChanged()
		}
	})
	background.Go(func() {
		// Old core images and update backups go first, so the updater
		// never adds to them.
		pruneUpdateLeftovers(opts.Home, lg)
		updates.Run(ctx)
	})
	if catalog != nil {
		background.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case generation := <-catalog.Updates():
					for _, ws := range runtime.Workspaces() {
						ws.ModelCatalogUpdated(generation)
					}
				}
			}
		})
		catalog.Start()
	}
	if !opts.Server {
		background.Go(func() {
			superviseIdleCore(ctx, runtime, opts.Grace, cancel, lg)
		})
	}

	serveErr := core.Serve(ctx, runtime, endpoint)
	cancel()
	lg.Info("CORE", "stopping")
	closing.start(lg, coreCloseSlow, coreCloseLimit, func() {
		_ = removeCoreOwner(opts.Home, owner.Generation) // still under the lifetime lock
		_ = lg.Close()
		os.Exit(1)
	})
	background.Wait()
	_ = remoteHost.Close()
	closeErr := runtime.Close()
	if serveErr != nil && !errors.Is(serveErr, context.Canceled) && !errors.Is(serveErr, net.ErrClosed) {
		return errors.Join(serveErr, closeErr)
	}
	return closeErr
}

// updateCoreData brings every saved database to the formats of this build
// before the core opens any of them. While an update runs, shells that connect
// see its progress; while the core only checks its data, they wait in the
// endpoint's queue. The endpoint stays the same for the sessions that follow.
func updateCoreData(ctx context.Context, dataDir, owner string, grace time.Duration, endpoint *core.HandoffListener, lg *logger.ProcessLog) (coreprotocol.DataUpdate, damagedsession.Set, error) {
	server := core.NewDataUpdateServer(owner)
	serving, stopServing := context.WithCancel(ctx)
	served := make(chan error, 1)
	var serve sync.Once
	show := func() { serve.Do(func() { go func() { served <- server.Serve(serving, endpoint) }() }) }
	updating, stopUpdating := context.WithCancel(ctx)
	go func() {
		select {
		case <-server.Stopped():
			stopUpdating()
		case <-updating.Done():
		}
	}()
	theme, nerdFont := "", (*bool)(nil)
	if fc, err := loadFileConfigFrom(ConfigPath()); err == nil {
		if fc.Theme != nil {
			theme = fc.Theme.Preset
		}
		if fc.UI != nil {
			nerdFont = fc.UI.UseNerdFont
		}
	}
	runner := &dataupdate.Runner{DataDir: dataDir, Stores: dataStores(), Progress: server, Theme: theme, NerdFont: nerdFont, Grace: grace, Show: show,
		Log: func(level, msg string, pairs ...any) {
			if level == "INFO" {
				lg.Info("UPDATE", msg, pairs...)
			} else {
				lg.Warn("UPDATE", msg, pairs...)
			}
		}}
	updated, err := runner.Run(updating)
	stopUpdating()
	stopServing()
	serve.Do(func() { served <- nil })
	return updated, runner.Damage, errors.Join(err, <-served)
}

// superviseIdleCore stops a non-server core only after zero clients and zero
// active work have persisted for the whole grace period. Draining refuses new
// connections atomically, so a racing attach can never reach a closing core.
func superviseIdleCore(ctx context.Context, runtime *core.Runtime, grace time.Duration, stop func(), lg *logger.ProcessLog) {
	interval := min(time.Second, max(grace/4, 10*time.Millisecond))
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			inspect, cancel := context.WithTimeout(ctx, 5*time.Second)
			idle, err := runtime.Idle(inspect, grace)
			cancel()
			if err != nil {
				// A workspace that does not answer in time does work.
				if !errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
					lg.Warn("CORE", "idle_inspection_failed", "error", err.Error())
				}
				continue
			}
			if idle && runtime.BeginDrain() {
				lg.Info("CORE", "idle_shutdown", "grace", grace.String())
				stop()
				return
			}
		}
	}
}

// listenCore claims the endpoint. A socket left by a crashed core is removed
// only by corewire's lock-guarded reclaim; a live owner is never displaced.
func listenCore(ctx context.Context, dataDir string) (net.Listener, error) {
	listener, err := corewire.ListenLocal(ctx, dataDir)
	if errors.Is(err, corewire.ErrOwned) {
		return nil, errCoreOwned
	}
	if err == nil {
		return listener, nil
	}
	reclaimed, reclaimErr := corewire.ReclaimStale(ctx, dataDir)
	if errors.Is(reclaimErr, corewire.ErrOwned) {
		return nil, errCoreOwned
	}
	if reclaimErr != nil || !reclaimed {
		return nil, errors.Join(err, reclaimErr)
	}
	listener, err = corewire.ListenLocal(ctx, dataDir)
	if errors.Is(err, corewire.ErrOwned) {
		return nil, errCoreOwned
	}
	return listener, err
}

// ConnectCore dials this user's core, starting a detached one when none is
// listening. Concurrent callers converge on the single owner of the endpoint.
// While the core updates saved data, ConnectCore waits for the update.
func ConnectCore(ctx context.Context, home, clientID string) (*coreclient.Client, error) {
	return afterDataUpdate(ctx, home, clientID, func() (*coreclient.Client, error) {
		return connectCore(ctx, home, clientID)
	})
}

// afterDataUpdate connects again each time the core refused the session to
// update saved data, after that update ended. It is for a caller that cannot
// show the update; the shell shows it instead (followDataUpdate).
func afterDataUpdate(ctx context.Context, home, clientID string, connect func() (*coreclient.Client, error)) (*coreclient.Client, error) {
	for {
		client, err := connect()
		if !coreclient.IsCoreUpdating(err) {
			return client, err
		}
		if err := coreclient.AwaitDataUpdate(ctx, localCarrier(DataDir(home)), clientID); err != nil {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// connectCore is ConnectCore without the wait: a core that updates saved data
// refuses the session with coreprotocol.FaultCoreUpdating.
func connectCore(ctx context.Context, home, clientID string) (*coreclient.Client, error) {
	return connectCoreWaiting(ctx, home, clientID, nil)
}

func connectCoreWaiting(ctx context.Context, home, clientID string, waiting func()) (*coreclient.Client, error) {
	dataDir := DataDir(home)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, 30*time.Second)
	client, err := dialCore(dialCtx, dataDir, clientID)
	cancelDial()
	if errors.Is(err, corewire.ErrAdministratorCore) {
		client, err = awaitStandardCore(ctx, dataDir, clientID)
	}
	if err == nil {
		// Image identity is not protocol identity: same-cohort clients may use
		// different native executable images without replacing their owner.
		return client, nil
	}
	if coreprotocol.OtherBuild(err) {
		if err := handoverCoreWaiting(ctx, home, waiting); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, coreclient.ErrNoCarrier) && !isCoreDraining(err) {
		return nil, fmt.Errorf("connect to existing core: %w", err)
	}

	owner, cancelOwner := context.WithTimeout(ctx, coreOwnerWait)
	defer cancelOwner()
	for attempt := 1; ; attempt++ {
		startErr := confirmCoreStart(owner, home, waiting)
		switch {
		case startErr == nil:
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := spawnCore(home); err != nil {
				return nil, fmt.Errorf("start core: %w", err)
			}
			return waitForStartedCore(ctx, home, clientID)
		case !errors.Is(startErr, errCoreOwned):
			if errors.Is(startErr, context.DeadlineExceeded) && owner.Err() != nil && ctx.Err() == nil {
				return nil, coreOwnerWaitError(home, startErr)
			}
			return nil, fmt.Errorf("confirm core absence: %w", startErr)
		}

		// A local endpoint can disappear, or explicitly refuse admission,
		// between the transport check and Hello. Start only after checking the
		// lifetime again. Other failures never authorize replacement.
		dialCtx, cancelDial := context.WithTimeout(owner, coreReadyWait)
		client, err := dialCore(dialCtx, dataDir, clientID)
		cancelDial()
		if err == nil {
			return client, nil
		}
		if !errors.Is(err, coreclient.ErrNoCarrier) && !isCoreDraining(err) {
			return nil, fmt.Errorf("connect to existing core: %w", err)
		}
		if waiting != nil {
			waiting()
		}
		if err := retry.Wait(owner, retry.Exponential(attempt, 25*time.Millisecond, 250*time.Millisecond)); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, coreOwnerWaitError(home, err)
		}
	}
}

// awaitStandardCore waits while a core with administrator rights runs. Crude
// keeps the rights of the process that started the core. It
// refuses standard processes: they could otherwise run commands with its
// rights. It closes about a minute after its last window when no work runs.
func awaitStandardCore(ctx context.Context, dataDir, clientID string) (*coreclient.Client, error) {
	fmt.Fprintln(shellMessageOutput(), "Crude runs with administrator rights in another window or session. Run this window as administrator to join it. Or stop Crude and start it again.")
	wait, cancel := context.WithTimeout(ctx, coreOwnerWait)
	defer cancel()
	for attempt := 1; ; attempt++ {
		if err := retry.Wait(wait, retry.Exponential(attempt, 250*time.Millisecond, time.Second)); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, &administratorCoreError{}
		}
		dialCtx, cancelDial := context.WithTimeout(wait, coreReadyWait)
		client, err := dialCore(dialCtx, dataDir, clientID)
		cancelDial()
		if !errors.Is(err, corewire.ErrAdministratorCore) {
			return client, err
		}
	}
}

type administratorCoreError struct{}

func (*administratorCoreError) Error() string {
	return "the running Crude core has administrator rights and did not close"
}

func (*administratorCoreError) UserText() string {
	return "Crude still runs with administrator rights in another window or session. Close it, then start Crude again."
}

func (*administratorCoreError) Unwrap() error { return corewire.ErrAdministratorCore }

func coreOwnerWaitError(home string, err error) error {
	return fmt.Errorf("the previous core did not finish in time. See %s: %w", CoreLogPath(home), err)
}

func waitForStartedCore(ctx context.Context, home, clientID string) (*coreclient.Client, error) {
	wait, cancel := context.WithTimeout(ctx, coreStartWait)
	defer cancel()
	for attempt := 1; ; attempt++ {
		client, err := dialCore(wait, DataDir(home), clientID)
		if err == nil {
			return client, nil
		}
		if wait.Err() != nil {
			return nil, fmt.Errorf("core did not become available (see %s): %w", CoreLogPath(home), errors.Join(err, wait.Err()))
		}
		if !errors.Is(err, coreclient.ErrNoCarrier) {
			return nil, fmt.Errorf("connect to starting core: %w", err)
		}
		if waitErr := retry.Wait(wait, retry.Exponential(attempt, 20*time.Millisecond, 250*time.Millisecond)); waitErr != nil {
			return nil, fmt.Errorf("core did not become available (see %s): %w", CoreLogPath(home), errors.Join(err, waitErr))
		}
	}
}

func dialCore(ctx context.Context, dataDir, clientID string) (*coreclient.Client, error) {
	return coreclient.Dial(ctx, localCarrier(dataDir), clientID)
}

func coreAbsent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)
}

func isCoreDraining(err error) bool {
	var fault *coreprotocol.Fault
	return errors.As(err, &fault) && fault.Code == "core_draining"
}

// localCarrier dials the per-user endpoint as a stream-mux carrier. The
// client dials again to resume its session after a lost carrier.
func localCarrier(dataDir string) coreclient.Dialer {
	return func(ctx context.Context) (corewire.Conn, error) {
		conn, err := corewire.DialLocal(ctx, dataDir)
		if coreAbsent(err) {
			// No core is running: sessions live in the core, so none survives.
			return nil, fmt.Errorf("%w: %v", coreclient.ErrNoCarrier, err)
		}
		if err != nil {
			return nil, err
		}
		return corewire.NewMux(conn, corewire.CarrierLocal, true), nil
	}
}

// spawnCore starts `crude --core` detached from the invoking terminal so it
// outlives the shell that started it. A losing concurrent start exits on its own.
func spawnCore(home string) error {
	if err := approveCoreStart(); err != nil {
		return err
	}
	if err := os.MkdirAll(DataDir(home), 0o700); err != nil {
		return err
	}
	// No core runs here: the caller proved its absence. The new core's own
	// output, from before its log opens, goes to the same file.
	if err := prepareCoreLog(home); err != nil {
		return err
	}
	logFile, err := os.OpenFile(CoreLogPath(home), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = logFile.Close() }()
	image, err := corefiles.StageRunningImage(home)
	if err != nil {
		return fmt.Errorf("stage core executable: %w", err)
	}
	cmd, err := startDetached(func() *exec.Cmd {
		cmd := exec.Command(image, "--core")
		cmd.Env = coreProfileEnv(home, "")
		// The core runs from its image; it updates the program that started it.
		if program, err := os.Executable(); err == nil {
			cmd.Env = append(cmd.Env, programEnv+"="+program)
		}
		cmd.Stdout, cmd.Stderr = logFile, logFile
		cmd.Dir = home
		return cmd
	})
	if err != nil {
		return err
	}
	// Reap without waiting on the core's lifetime.
	go func() { _ = cmd.Wait() }()
	return nil
}

// CoreStatus queries the running core without starting one.
func CoreStatus(ctx context.Context, home string) (coreprotocol.CoreStatus, error) {
	var status coreprotocol.CoreStatus
	clientID := core.NewClientID()
	client, err := afterDataUpdate(ctx, home, clientID, func() (*coreclient.Client, error) {
		return dialCore(ctx, DataDir(home), clientID)
	})
	if err != nil {
		return status, fmt.Errorf("core status unavailable: %w", err)
	}
	defer func() { _ = client.Close() }()
	err = client.Call(ctx, "", coreprotocol.CoreStatusMethod, &coreprotocol.Empty{}, &status)
	return status, err
}

type coreStopOutcomeError struct{ cause error }

func (e *coreStopOutcomeError) Error() string { return "core stop result unknown: " + e.cause.Error() }
func (e *coreStopOutcomeError) Unwrap() error { return e.cause }
func (*coreStopOutcomeError) UserText() string {
	return "Crude could not confirm that it stopped. Run crude --core-status before you try again."
}

// StopCore asks the running core to shut down. Active work refuses the stop
// unless force is set; the result names that work either way.
func StopCore(ctx context.Context, home string, force bool) (coreprotocol.ShutdownResult, error) {
	var result coreprotocol.ShutdownResult
	expected := os.Getenv(expectedCoreOwnerEnv)
	if expected != "" {
		owner, err := readCoreOwner(home)
		if err != nil {
			return result, err
		}
		if force || owner.Generation != expected {
			return result, errors.New("matching helper owner precondition failed")
		}
		exe, err := os.Executable()
		if err != nil {
			return result, err
		}
		if err := corefiles.VerifyImage(exe, owner.Digest); err != nil {
			return result, err
		}
	}
	conn, err := corewire.DialLocal(ctx, DataDir(home))
	if err != nil {
		return result, fmt.Errorf("core stop unavailable: %w", err)
	}
	carrier := corewire.NewMux(conn, corewire.CarrierLocal, true)
	defer func() { _ = carrier.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = carrier.Close() })
	defer stop()
	stream, err := carrier.OpenStream(ctx, corewire.ClassControl)
	if err != nil {
		return result, err
	}
	body, err := coreprotocol.EncodeLifecycleStop(force, expected)
	if err != nil {
		return result, err
	}
	if err := corewire.WriteMessage(stream, body); err != nil {
		return result, &coreStopOutcomeError{err}
	}
	body, err = corewire.NewReader(stream, coreprotocol.LifecycleMaxMessage).Next()
	if err != nil {
		return result, &coreStopOutcomeError{err}
	}
	result, err = coreprotocol.DecodeLifecycleResult(body)
	_ = stream.CloseWrite()
	if err != nil {
		return result, &coreStopOutcomeError{err}
	}
	return result, nil
}

// newWorkspace constructs a retained workspace exactly as an interactive start
// does: the initial badge is the main agent's model, and every workspace shares
// one account manager and the application configuration callbacks.
func (a *App) newWorkspace(root string, lg workspace.Logger) (*workspace.Workspace, error) {
	if root == "" {
		return nil, errors.New("workspace root is required")
	}
	a.configMu.Lock()
	fc := a.fc
	a.configMu.Unlock()
	initialModel := FileConfigToSession(fc).ActiveDefaultCategory().Model
	ws := workspace.NewWorkspace(root, initialModel, session.ResolveUsername(), a.initialSettingsFrom(fc), lg)
	// Construction currently provides these services eagerly. Do not admit a
	// partially initialized workspace if a constructor ever fails silently.
	if ws.Git == nil || ws.Documents == nil || ws.LiveDocuments == nil || ws.Terminals == nil {
		ws.Close()
		return nil, errors.New("workspace construction failed: Git, document and terminal services are required")
	}
	a.configureWorkspace(ws)
	ws.StartTemporaryCleanup()
	return ws, nil
}
