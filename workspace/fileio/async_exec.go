package fileio

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"crude/internal/logger"
	"crude/types/command"
)

const (
	AsyncRunning   = command.Running
	AsyncCompleted = command.Completed
	AsyncFailed    = command.Failed
	AsyncKilled    = command.Killed

	// DefaultOutputChunkBytes bounds one model-visible async output read.
	// Commands retain their complete captured output; callers page explicitly.
	DefaultOutputChunkBytes = 32 << 10
	// MaxOutputChunkBytes prevents a single caller override from flooding the
	// provider context even when the command produced substantially more output.
	MaxOutputChunkBytes = 64 << 10
)

type AsyncCmdInfo struct {
	TaskID    string
	Progress  command.Progress
	Handle    string
	Command   string
	CWD       string
	PID       int
	Status    command.Status
	StartedAt time.Time
	EndedAt   time.Time
	Duration  time.Duration
	ExitCode  int
	Error     string
	TimedOut  bool
	Uncertain bool
	// OutputBytes is the complete number of raw stdout+stderr bytes retained
	// under Handle at the instant this snapshot was taken.
	OutputBytes int
	// Captured once at settlement for durable human audit, without advancing
	// either model output cursor. Never included in ordinary status snapshots.
	SettledOutput *command.Result
}

// OutputPage is one contiguous bounded read from retained command output.
type OutputPage struct {
	Command    string                   `json:"command,omitempty"`
	CWD        string                   `json:"cwd,omitempty"`
	Descriptor command.OutputDescriptor `json:"descriptor"`
	SinceByte  int                      `json:"since_byte"`
	NextByte   int                      `json:"next_byte"`
	HasMore    bool                     `json:"has_more"`
	// OutputEncoding is omitted for ordinary UTF-8 text. A base64 value means
	// Output encodes the exact raw ShownRanges bytes because the requested byte
	// interval was not independently valid UTF-8 (for example, a mid-rune cursor
	// or binary command output).
	OutputEncoding string `json:"output_encoding,omitempty"`
	Output         string `json:"output"`
}

type AsyncCmdRef struct {
	TaskID    string
	Handle    string
	PID       int
	StartedAt time.Time
}

var (
	ErrAsyncCommandNotFound   = errors.New("async command not found")
	ErrAsyncCommandNotRunning = errors.New("async command is no longer running")
	ErrAsyncCommandReplaced   = errors.New("async command identity no longer matches")
)

func (info AsyncCmdInfo) Ref() AsyncCmdRef {
	return AsyncCmdRef{TaskID: info.TaskID, Handle: info.Handle, PID: info.PID, StartedAt: info.StartedAt}
}

// ExecutionID is the immutable identity shared by job controls and the transcript.
func (ref AsyncCmdRef) ExecutionID() string { return command.JobID(ref.TaskID, ref.PID, ref.StartedAt) }

func (ref AsyncCmdRef) matches(info AsyncCmdInfo) bool {
	return ref.Handle == info.Handle && ref.TaskID == info.TaskID && ref.PID == info.PID && ref.StartedAt.Equal(info.StartedAt) && ref.ExecutionID() != ""
}

// HasExitCode distinguishes a process exit from completion of an in-process job.
func (info AsyncCmdInfo) HasExitCode() bool {
	return info.TaskID == "" && (info.Status == AsyncCompleted || info.Status == AsyncFailed)
}

type ownedCommandTree struct {
	wait  func() error
	kill  func() error
	close func()
}

// CommandOptions binds an owner's receipt to a process start and settlement.
// DirectArgv is only for owner-constructed, already validated inspections.
// It skips shell evaluation and profiles.
type CommandOptions struct {
	DirectArgv  []string
	Environment []string
	Prepare     func(cwd string, argv []string, shell command.Shell) (func(command.Result) error, error)
	// StartContext prevents a queued call from starting after its owner
	// cancels. The process keeps its normal manager ownership after launch.
	StartContext context.Context
}

func (opts *CommandOptions) checkStart() error {
	if opts != nil && opts.StartContext != nil {
		return opts.StartContext.Err()
	}
	return nil
}

func (opts *CommandOptions) prepare(cmd *exec.Cmd, shell command.Shell) (func(command.Result) error, error) {
	if opts == nil || opts.Prepare == nil {
		return nil, nil
	}
	return opts.Prepare(cmd.Dir, slices.Clone(cmd.Args), shell)
}

func (st *asyncCmdState) publishOutcome(ctxErr, waitErr error, complete func(command.Result) error, detached bool) {
	st.mu.Lock()
	st.processSettled = true
	if complete == nil {
		st.finishOutcome(ctxErr, waitErr)
		st.mu.Unlock()
		return
	}
	info := st.info
	st.mu.Unlock()
	info.ExitCode = -1
	info.finishOutcome(ctxErr, waitErr)
	info.computeDuration()
	result := st.outputExcerpt(info)
	result.Uncertain = result.Uncertain || detached
	if result.ExitCode != nil && (info.ExitCode < 0 || info.Uncertain) {
		result.ExitCode = nil
		result.Uncertain = true
	}
	if err := complete(result); err != nil {
		if info.Status == AsyncCompleted {
			info.Status = AsyncFailed
		}
		info.Error = errors.Join(errors.New("could not confirm investigation evidence"), err).Error()
		info.Uncertain = true
	}
	st.mu.Lock()
	// A synchronous command may have been promoted while the receipt settled.
	info.Handle = st.info.Handle
	st.info = info
	st.signalOutput()
	st.mu.Unlock()
}

func finishStartFailure(complete func(command.Result) error, line, cwd string, resultErr *error) {
	if complete != nil {
		result := command.Result{
			Command: line, CWD: cwd, Error: (*resultErr).Error(), Uncertain: true,
			OutputDescriptor: command.OutputDescriptor{Status: command.Failed},
		}
		if errors.Is(*resultErr, context.Canceled) {
			result.Cancelled, result.OutputDescriptor.Status = true, command.Killed
		}
		*resultErr = errors.Join(*resultErr, complete(result))
	}
}

func uncertainTreeStop(err error) error {
	if err == nil || errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return &CommandTreeUnverifiedError{Err: err}
}

func joinTreeStop(waitErr, stopErr error) error {
	if stopErr == nil || errors.Is(stopErr, os.ErrProcessDone) {
		return waitErr
	}
	return errors.Join(waitErr, uncertainTreeStop(stopErr))
}

type asyncCmdState struct {
	cmd              *exec.Cmd
	output           bytes.Buffer
	cancel           context.CancelFunc
	info             AsyncCmdInfo
	done             chan struct{}
	cleanup          func()
	mu               sync.Mutex
	outputMu         sync.Mutex
	outputChanged    chan struct{} // closed once on the next output/status/removal change
	input            io.WriteCloser
	interactionLease chan struct{}
	outputCursor     int
	readCursor       int
	// noticeBytes is the output the owner already received in full with its
	// settle notice. It is not a read cursor; read_async_output never moves it.
	noticeBytes    int
	tree           *ownedCommandTree
	settleOnce     sync.Once
	processSettled bool
}

func (st *asyncCmdState) killGroup() {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.processSettled || st.info.Status != AsyncRunning {
		return
	}
	st.cancel()
	if st.tree != nil {
		_ = st.tree.kill()
	} else if st.cmd != nil && st.cmd.Process != nil {
		_ = cancelProcess(st.cmd)
	}
}

// settle maps exec.ErrWaitDelay, which Wait returns only when the command
// otherwise succeeded, to success and records why output stopped.
func (st *asyncCmdState) settle(err error) error {
	var unverified *CommandTreeUnverifiedError
	if errors.As(err, &unverified) {
		return err
	}
	if !errors.Is(err, exec.ErrWaitDelay) {
		return err
	}
	_, _ = st.Write([]byte(detachedOutputNote))
	return nil
}

// finishOutcome runs under st.mu after waiting for the owned leader. A request
// to stop is not evidence that the tree actually stopped.
func (st *asyncCmdState) finishOutcome(ctxErr, waitErr error) {
	st.info.finishOutcome(ctxErr, waitErr)
	st.signalOutput()
}

func (info *AsyncCmdInfo) finishOutcome(ctxErr, waitErr error) {
	info.EndedAt = time.Now()
	if waitErr == nil {
		info.Status, info.ExitCode = AsyncCompleted, 0
		return
	}
	var unverified *CommandTreeUnverifiedError
	if !errors.As(waitErr, &unverified) {
		switch ctxErr {
		case context.Canceled:
			info.Status, info.Error = AsyncKilled, "killed"
			return
		case context.DeadlineExceeded:
			info.Status, info.Error = AsyncKilled, "timed out"
			info.TimedOut = true
			return
		}
	}
	info.Status, info.Error = AsyncFailed, waitErr.Error()
	info.Uncertain = unverified != nil
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		info.ExitCode = exitErr.ExitCode()
	}
}

func (st *asyncCmdState) Write(data []byte) (int, error) {
	st.outputMu.Lock()
	n, err := st.output.Write(data)
	st.signalOutputLocked()
	st.outputMu.Unlock()
	return n, err
}

// detachedOutputNote marks output the owned tree no longer controls: the
// command succeeded, but a process that left its session kept the pipe open.
const detachedOutputNote = "\n[crude: a process started by this command detached and kept its output open; its later output is not captured]\n"

// commandPipeGrace bounds Wait after the owned tree has ended: a process that
// left the command's session can hold an inherited output pipe indefinitely.
const commandPipeGrace = time.Second

func setProcessGroupCmd(ctx context.Context, name string, arg ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, arg...)
	c.WaitDelay = commandPipeGrace
	setCmdSysProcAttr(c)
	c.Cancel = func() error {
		return cancelProcess(c)
	}
	return c
}

type AsyncCommandManager struct {
	mu          sync.Mutex
	commands    map[string]*asyncCmdState
	tasks       map[string]*asyncCmdState // admitted in-process work, including before promotion
	reserved    map[string]bool
	autoCounter int
	closing     bool
	tempDir     string
	shell       func() command.Shell
	startWg     sync.WaitGroup
	logger      *logger.Logger
	// settleObserver reports tracked commands' terminal states to their owner.
	settleObserver func(AsyncCmdInfo)
}

// SetSettleObserver installs the owner's notification for tracked background
// commands, so agents learn that work finished instead of polling. It runs
// once per tracked command after its terminal state is final, including one
// that settled while being promoted. A command that finished inside a blocking
// call was already reported by that call and is never tracked or reported.
func (m *AsyncCommandManager) SetSettleObserver(observe func(AsyncCmdInfo)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settleObserver = observe
}

func (m *AsyncCommandManager) notifySettled(state *asyncCmdState) {
	select {
	case <-state.done:
	default:
		return
	}
	m.mu.Lock()
	observe, closing := m.settleObserver, m.closing
	state.mu.Lock()
	handle := state.info.Handle
	state.mu.Unlock()
	tracked := handle != "" && m.commands[handle] == state
	m.mu.Unlock()
	if observe == nil || closing || !tracked {
		return
	}
	// Owners persist and deliver asynchronously; never block process reaping.
	go func() {
		if state.interactionLease != nil {
			// An exec-session call that is returning this exit already reports
			// it. Wait for that call; its snapshot marks the outcome observed.
			state.interactionLease <- struct{}{}
			defer func() { <-state.interactionLease }()
		}
		state.settleOnce.Do(func() {
			state.mu.Lock()
			info := state.info
			state.mu.Unlock()
			state.outputMu.Lock()
			info.OutputBytes = state.output.Len()
			state.outputMu.Unlock()
			info.computeDuration()
			result := state.outputExcerpt(info)
			info.SettledOutput = &result
			observe(info)
		})
	}()
}

func (st *asyncCmdState) outputExcerpt(info AsyncCmdInfo) command.Result {
	st.outputMu.Lock()
	defer st.outputMu.Unlock()
	raw := st.output.Bytes()
	d := command.OutputDescriptor{Handle: info.Handle, Status: info.Status, TotalBytes: len(raw)}
	var output string
	if len(raw) > 0 {
		d.ShownRanges = []command.OutputRange{{StartByte: 0, EndByte: len(raw)}}
	}
	if len(raw) > DefaultOutputChunkBytes {
		head := utf8PrefixBoundary(string(raw[:DefaultOutputChunkBytes/2+utf8.UTFMax]), DefaultOutputChunkBytes/2)
		tail := len(raw) - DefaultOutputChunkBytes/2
		for tail < len(raw) && !utf8.RuneStart(raw[tail]) {
			tail++
		}
		d.OmittedBytes = tail - head
		d.ShownRanges = []command.OutputRange{{StartByte: 0, EndByte: head}, {StartByte: tail, EndByte: len(raw)}}
		output = string(raw[:head]) + fmt.Sprintf("\n\n... %d output bytes omitted ...\n\n", d.OmittedBytes) + string(raw[tail:])
	} else {
		output = string(raw)
	}
	result := command.Result{TaskID: info.TaskID, ExecutionID: info.Ref().ExecutionID(), Command: info.Command, CWD: info.CWD, PID: info.PID, WallTimeSeconds: info.Duration.Seconds(), Error: info.Error, OutputDescriptor: d, Output: output, TimedOut: info.TimedOut, Uncertain: info.Uncertain}
	result.Cancelled = info.Status == AsyncKilled && !info.TimedOut
	if info.HasExitCode() {
		code := info.ExitCode
		result.ExitCode = &code
	}
	result.Output, result.OutputEncoding = commandOutputPayload(output)
	return result
}

// markSettleObserved records that a caller already returned this command's
// terminal state, so the owner is not told the same outcome twice.
func (st *asyncCmdState) markSettleObserved() {
	st.settleOnce.Do(func() {})
}

// RetainSettled keeps a finished command's complete output addressable under
// handle. The blocking call already returned its outcome, so the settle
// observer does not report it again.
func (m *AsyncCommandManager) RetainSettled(uc *UntrackedCmd, handle string) (*AsyncCmdInfo, error) {
	uc.state.markSettleObserved()
	return m.Promote(uc, handle)
}

func NewAsyncCommandManager() *AsyncCommandManager {
	return &AsyncCommandManager{
		commands: make(map[string]*asyncCmdState),
		reserved: make(map[string]bool),
	}
}

func NewAsyncCommandManagerWithLogger(lg *logger.Logger) *AsyncCommandManager {
	return &AsyncCommandManager{
		commands: make(map[string]*asyncCmdState),
		reserved: make(map[string]bool),
		logger:   lg,
	}
}

func (m *AsyncCommandManager) SetLogger(lg *logger.Logger) {
	m.logger = lg
}

// SetTempDir configures the cross-platform transient directory advertised to
// agents and inherited by their commands as CRUDE_TEMP_DIR.
func (m *AsyncCommandManager) SetTempDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("command temp directory is empty")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create command temp directory: %w", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.commands) > 0 || len(m.reserved) > 0 {
		return errors.New("cannot change command temp directory after commands started")
	}
	m.tempDir = dir
	return nil
}

func (m *AsyncCommandManager) TempDir() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tempDir
}

func commandEnvironmentWithTemp(existing []string, tempDir string) []string {
	if strings.TrimSpace(tempDir) == "" {
		return existing
	}
	environment := existing
	if environment == nil {
		environment = os.Environ()
	} else {
		environment = append([]string(nil), environment...)
	}
	const key = "CRUDE_TEMP_DIR"
	replacement := key + "=" + tempDir
	for index, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(name, key) {
			environment[index] = replacement
			return environment
		}
	}
	return append(environment, replacement)
}

func (m *AsyncCommandManager) Start(handle, command, cwd string, timeoutSeconds int, options ...*CommandOptions) (_ *AsyncCmdInfo, resultErr error) {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return nil, errors.New("async command manager is closing")
	}
	if _, ok := m.commands[handle]; ok || m.reserved[handle] {
		m.mu.Unlock()
		return nil, fmt.Errorf("async command handle %q already in use; kill it first or use a different handle", handle)
	}
	m.reserved[handle] = true
	m.startWg.Add(1)
	tempDir, resolve := m.tempDir, m.shell
	m.mu.Unlock()
	defer m.startWg.Done()
	shell := resolveShell(resolve)
	releaseReservation := func() {
		m.mu.Lock()
		delete(m.reserved, handle)
		m.mu.Unlock()
	}

	ctx, cancel := context.WithCancel(context.Background())
	if timeoutSeconds > 0 {
		ctx, cancel = context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	}

	opts := firstCommandOptions(options)
	c, cleanup, err := prepareShellCommand(ctx, shell, command, cwd, tempDir, false, opts)
	if err != nil {
		cancel()
		releaseReservation()
		return nil, err
	}
	complete, err := opts.prepare(c, shell)
	if err != nil {
		cancel()
		cleanup()
		releaseReservation()
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			finishStartFailure(complete, command, c.Dir, &resultErr)
		}
	}()

	state := &asyncCmdState{
		cmd:     c,
		cancel:  cancel,
		done:    make(chan struct{}),
		cleanup: cleanup,
		info: AsyncCmdInfo{
			Handle:    handle,
			Command:   command,
			CWD:       c.Dir,
			Status:    AsyncRunning,
			StartedAt: time.Now(),
		},
	}
	// os/exec gives equal writers one shared pipe. Capture the order bytes
	// reach that pipe, rather than racing separate stdout and stderr readers.
	c.Stdout, c.Stderr = state, state
	c.Cancel = func() error { state.killGroup(); return nil }

	if err := opts.checkStart(); err != nil {
		cancel()
		cleanup()
		releaseReservation()
		return nil, err
	}
	if err := c.Start(); err != nil {
		cancel()
		cleanup()
		releaseReservation()
		if m.logger != nil {
			m.logger.Error("ASYNC", "start_failed", "handle", handle, "error", err.Error())
		}
		return nil, fmt.Errorf("failed to start async command %q: %w", handle, err)
	}
	state.info.PID = c.Process.Pid
	tree, err := ownProcessTree(c)
	if err != nil {
		state.killGroup()
		_ = c.Wait()
		cleanup()
		releaseReservation()
		return nil, err
	}
	state.mu.Lock()
	state.tree = tree
	state.mu.Unlock()
	state.cleanup = func() { tree.close(); cleanup() }
	if err := resumeOwnedProcess(c); err != nil {
		state.killGroup()
		_ = c.Wait()
		state.cleanup()
		releaseReservation()
		return nil, err
	}

	m.mu.Lock()
	m.commands[handle] = state
	delete(m.reserved, handle)
	m.mu.Unlock()

	if m.logger != nil {
		m.logger.Info("ASYNC", "start", "handle", handle, "pid", c.Process.Pid, "timeout", timeoutSeconds)
	}

	go func() {
		defer m.notifySettled(state)
		defer close(state.done)
		defer state.cleanup()
		waitErr := tree.wait()
		err := state.settle(waitErr)
		state.publishOutcome(ctx.Err(), err, complete, errors.Is(waitErr, exec.ErrWaitDelay))
		if m.logger != nil {
			state.mu.Lock()
			defer state.mu.Unlock()
			switch state.info.Status {
			case AsyncKilled:
				if ctx.Err() == context.Canceled {
					m.logger.Warn("ASYNC", "killed", "handle", handle, "pid", state.info.PID, "duration", time.Since(state.info.StartedAt).Round(time.Second).String())
				} else {
					m.logger.Warn("ASYNC", "timeout", "handle", handle, "pid", state.info.PID, "timeout_seconds", timeoutSeconds)
				}
			case AsyncFailed:
				m.logger.Warn("ASYNC", "failed", "handle", handle, "pid", state.info.PID, "exit_code", state.info.ExitCode, "error", state.info.Error)
			case AsyncCompleted:
				m.logger.Info("ASYNC", "completed", "handle", handle, "pid", state.info.PID, "duration", time.Since(state.info.StartedAt).Round(time.Second).String())
			}
		}
	}()

	state.mu.Lock()
	info := state.info
	state.mu.Unlock()
	return &info, nil
}

func (m *AsyncCommandManager) Check(handle string) (*AsyncCmdInfo, bool) {
	m.mu.Lock()
	state, ok := m.commands[handle]
	m.mu.Unlock()
	if !ok {
		if m.logger != nil {
			m.logger.Debug("ASYNC", "check_not_found", "handle", handle)
		}
		return nil, false
	}
	state.mu.Lock()
	info := state.info
	state.mu.Unlock()
	state.outputMu.Lock()
	info.OutputBytes = state.output.Len()
	state.outputMu.Unlock()
	info.computeDuration()
	if m.logger != nil {
		m.logger.Debug("ASYNC", "check", "handle", handle, "status", info.Status, "pid", info.PID)
	}
	return &info, true
}

func (m *AsyncCommandManager) Kill(handle string) error {
	info, ok := m.Check(handle)
	if !ok {
		return fmt.Errorf("%w: %q", ErrAsyncCommandNotFound, handle)
	}
	if info.Status != AsyncRunning {
		return nil
	}
	return m.KillRef(info.Ref())
}

func (m *AsyncCommandManager) KillRef(ref AsyncCmdRef) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, ok := m.commands[ref.Handle]
	if !ok {
		return fmt.Errorf("%w: %q", ErrAsyncCommandNotFound, ref.Handle)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if !ref.matches(state.info) {
		return fmt.Errorf("%w: %q", ErrAsyncCommandReplaced, ref.Handle)
	}
	if state.info.Status != AsyncRunning || state.processSettled || (state.info.TaskID == "" && state.tree == nil) {
		return fmt.Errorf("%w: %q", ErrAsyncCommandNotRunning, ref.Handle)
	}
	if m.logger != nil {
		m.logger.Info("ASYNC", "kill", "handle", ref.Handle, "pid", ref.PID)
	}
	state.cancel()
	if state.info.TaskID != "" {
		return nil
	}
	if err := state.tree.kill(); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			return fmt.Errorf("%w: %q", ErrAsyncCommandNotRunning, ref.Handle)
		}
		return err
	}
	return nil
}

func normalizeOutputLimit(maxBytes int) int {
	if maxBytes <= 0 {
		return DefaultOutputChunkBytes
	}
	return min(maxBytes, MaxOutputChunkBytes)
}

// ReadOutputPage reads one bounded page from an exact raw byte cursor.
func (m *AsyncCommandManager) ReadOutputPage(handle string, sinceByte, maxBytes int) (OutputPage, error) {
	if sinceByte < 0 {
		return OutputPage{}, errors.New("async output cursor cannot be negative")
	}
	return m.readOutputPage(handle, sinceByte, maxBytes, false)
}

// ReadOutputTail reads the latest bounded page, without counting skipped
// earlier bytes as read. Its next byte can be used to continue following.
func (m *AsyncCommandManager) ReadOutputTail(handle string, maxBytes int) (OutputPage, error) {
	return m.readOutputPage(handle, 0, maxBytes, true)
}

func (m *AsyncCommandManager) readOutputPage(handle string, sinceByte, maxBytes int, tail bool) (OutputPage, error) {
	// A handle is only a key in this manager. Neither the handle nor the
	// command line/output ever resolves to a path to open.
	m.mu.Lock()
	state, ok := m.commands[handle]
	m.mu.Unlock()
	if !ok {
		if m.logger != nil {
			m.logger.Warn("ASYNC", "read_output_not_found", "handle", handle)
		}
		return OutputPage{}, fmt.Errorf("async command handle %q not found", handle)
	}
	maxBytes = normalizeOutputLimit(maxBytes)
	state.mu.Lock()
	info := state.info
	state.outputMu.Lock()
	total := state.output.Len()
	if tail {
		sinceByte = max(0, total-maxBytes)
	}
	start := min(sinceByte, total)
	end := start + min(maxBytes, total-start)
	var raw string
	if start < end {
		raw = string(state.output.Bytes()[start:end])
	}
	if !tail {
		state.readCursor = max(state.readCursor, end)
	}
	state.outputMu.Unlock()
	// Capture status and bytes together: a completed page must never miss a
	// final write that raced its read.
	state.mu.Unlock()
	out, encoding := commandOutputPayload(raw)
	descriptor := command.OutputDescriptor{Handle: handle, Status: info.Status, TotalBytes: total}
	if end > sinceByte && sinceByte < total {
		descriptor.ShownRanges = []command.OutputRange{{StartByte: sinceByte, EndByte: end}}
	}
	page := OutputPage{Command: info.Command, CWD: info.CWD, Descriptor: descriptor, SinceByte: sinceByte, NextByte: end, HasMore: end < total, OutputEncoding: encoding, Output: out}
	if m.logger != nil {
		m.logger.Debug("ASYNC", "read_output", "handle", handle, "bytes", len(out), "since_byte", sinceByte, "total", total, "next_byte", end, "status", info.Status)
	}
	return page, nil

}

// ObserveOutput snapshots exact-identity bytes without consuming the agent's
// cursor. changed closes on the next write, settlement or removal. The channel
// is captured under the output lock with the snapshot, so a waiting viewer
// cannot miss a write. No viewer callback runs in the process writer.
func (m *AsyncCommandManager) ObserveOutput(ref AsyncCmdRef, sinceByte, maxBytes int) ([]byte, int, AsyncCmdInfo, <-chan struct{}, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.commands[ref.Handle]
	if state == nil {
		return nil, 0, AsyncCmdInfo{}, nil, fmt.Errorf("%w: %q", ErrAsyncCommandNotFound, ref.Handle)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	info := state.info
	if !ref.matches(info) {
		return nil, 0, AsyncCmdInfo{}, nil, fmt.Errorf("%w: %q", ErrAsyncCommandReplaced, ref.Handle)
	}
	if sinceByte < 0 || maxBytes <= 0 || maxBytes > MaxOutputChunkBytes {
		return nil, 0, info, nil, errors.New("async output range is invalid")
	}
	state.outputMu.Lock()
	defer state.outputMu.Unlock()
	if state.outputChanged == nil {
		state.outputChanged = make(chan struct{})
	}
	total := state.output.Len()
	var raw []byte
	if sinceByte < total {
		end := sinceByte + min(total-sinceByte, maxBytes)
		raw = append([]byte(nil), state.output.Bytes()[sinceByte:end]...)
	}
	info.OutputBytes, info.SettledOutput = total, nil
	return raw, total, info, state.outputChanged, nil
}

func (st *asyncCmdState) signalOutput() {
	st.outputMu.Lock()
	defer st.outputMu.Unlock()
	st.signalOutputLocked()
}

func (st *asyncCmdState) signalOutputLocked() {
	if st.outputChanged != nil {
		close(st.outputChanged)
		st.outputChanged = nil
	}
}

func (m *AsyncCommandManager) ReadOutputLimit(handle string, sinceByte, maxBytes int) (out string, nextByte, totalBytes int, err error) {
	page, err := m.ReadOutputPage(handle, sinceByte, maxBytes)
	if err != nil {
		return "", 0, 0, err
	}
	return page.Output, page.NextByte, page.Descriptor.TotalBytes, nil
}

func (m *AsyncCommandManager) ReadOutput(handle string, sinceByte int) (string, int, error) {
	out, next, _, err := m.ReadOutputLimit(handle, sinceByte, DefaultOutputChunkBytes)
	return out, next, err
}

func (m *AsyncCommandManager) OutputTail(handle string, maxBytes int) string {
	m.mu.Lock()
	state, ok := m.commands[handle]
	m.mu.Unlock()
	if !ok {
		return ""
	}
	state.outputMu.Lock()
	defer state.outputMu.Unlock()
	n := state.output.Len()
	if n <= 0 {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = 250
	}
	start := n - min(n, maxBytes)
	return string(state.output.Bytes()[start:n])
}

func (m *AsyncCommandManager) List() []AsyncCmdInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := make([]AsyncCmdInfo, 0, len(m.commands))
	for _, state := range m.commands {
		state.mu.Lock()
		info := state.info
		state.mu.Unlock()
		state.outputMu.Lock()
		info.OutputBytes = state.output.Len()
		state.outputMu.Unlock()
		info.computeDuration()
		list = append(list, info)
	}
	return list
}

func (info *AsyncCmdInfo) computeDuration() {
	if info.Status == AsyncRunning {
		info.Duration = time.Since(info.StartedAt)
	} else {
		info.Duration = info.EndedAt.Sub(info.StartedAt)
	}
}

func (m *AsyncCommandManager) Cleanup(handle string) {
	m.mu.Lock()
	if state, ok := m.commands[handle]; ok {
		state.signalOutput()
		if m.logger != nil {
			m.logger.Debug("ASYNC", "cleanup", "handle", handle)
		}
		delete(m.commands, handle)
	}
	m.mu.Unlock()
}

type UntrackedCmd struct {
	state  *asyncCmdState
	cancel context.CancelFunc
	logger *logger.Logger
}

// StartUntracked runs an agent command line in the manager's agent shell.
func (m *AsyncCommandManager) StartUntracked(command, cwd string, timeoutSeconds int, options ...*CommandOptions) (*UntrackedCmd, error) {
	return m.startUntracked(nil, command, cwd, timeoutSeconds, nil, firstCommandOptions(options))
}

// StartUntrackedIn runs a command line that its caller quoted for shell, such
// as SystemShell, independently of the agent command shell.
func (m *AsyncCommandManager) StartUntrackedIn(shell command.Shell, line, cwd string, timeoutSeconds int) (*UntrackedCmd, error) {
	return m.startUntracked(&shell, line, cwd, timeoutSeconds, nil, nil)
}

func firstCommandOptions(options []*CommandOptions) *CommandOptions {
	if len(options) != 0 {
		return options[0]
	}
	return nil
}

func (m *AsyncCommandManager) startUntracked(shell *command.Shell, command, cwd string, timeoutSeconds int, interactive *InteractiveOptions, opts *CommandOptions) (_ *UntrackedCmd, resultErr error) {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return nil, errors.New("async command manager is closing")
	}
	m.startWg.Add(1)
	tempDir, resolve := m.tempDir, m.shell
	m.mu.Unlock()
	defer m.startWg.Done()
	if interactive != nil && interactive.Shell.Path != "" {
		shell = &interactive.Shell
	} else if shell == nil {
		resolved := resolveShell(resolve)
		shell = &resolved
	}
	ctx, cancel := context.WithCancel(context.Background())
	if timeoutSeconds > 0 {
		ctx, cancel = context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	}

	login := interactive != nil && interactive.Login
	c, cleanup, err := prepareShellCommand(ctx, *shell, command, cwd, tempDir, login, opts)
	if err != nil {
		cancel()
		return nil, err
	}
	complete, err := opts.prepare(c, *shell)
	if err != nil {
		cancel()
		cleanup()
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			finishStartFailure(complete, command, c.Dir, &resultErr)
		}
	}()

	state := &asyncCmdState{
		cmd:     c,
		cancel:  cancel,
		done:    make(chan struct{}),
		cleanup: cleanup,
		info: AsyncCmdInfo{
			Command:   command,
			CWD:       c.Dir,
			Status:    AsyncRunning,
			StartedAt: time.Now(),
		},
	}
	c.Stdout = state
	c.Stderr = state
	c.Cancel = func() error { state.killGroup(); return nil }

	var outputDone <-chan struct{}
	start := c.Start
	if interactive != nil {
		state.interactionLease = make(chan struct{}, 1)
		start = func() error {
			var startErr error
			state.input, outputDone, startErr = startInteractiveProcess(c, interactive.TTY, state)
			return startErr
		}
	}
	if err := opts.checkStart(); err != nil {
		cancel()
		cleanup()
		return nil, err
	}
	if err := start(); err != nil {
		cancel()
		cleanup()
		return nil, fmt.Errorf("failed to start command: %w", err)
	}
	state.info.PID = c.Process.Pid
	tree, err := ownProcessTree(c)
	if err != nil {
		state.killGroup()
		_ = c.Wait()
		if state.input != nil {
			_ = state.input.Close()
		}
		if outputDone != nil {
			<-outputDone
		}
		cleanup()
		return nil, err
	}
	state.mu.Lock()
	state.tree = tree
	state.mu.Unlock()
	state.cleanup = func() {
		if state.input != nil {
			_ = state.input.Close()
		}
		tree.close()
		cleanup()
	}
	if err := resumeOwnedProcess(c); err != nil {
		state.killGroup()
		_ = c.Wait()
		state.cleanup()
		if outputDone != nil {
			<-outputDone
		}
		return nil, err
	}

	lg := m.logger
	go func() {
		defer m.notifySettled(state)
		defer close(state.done)
		defer state.cleanup()
		waitErr := tree.wait()
		err := state.settle(waitErr)
		if outputDone != nil {
			// Closing a PTY after process exit is safe after its final output drains.
			select {
			case <-outputDone:
			case <-time.After(time.Second):
				_ = state.input.Close()
				<-outputDone
			}
		}
		state.publishOutcome(ctx.Err(), err, complete, errors.Is(waitErr, exec.ErrWaitDelay))
	}()

	return &UntrackedCmd{state: state, cancel: cancel, logger: lg}, nil
}

func (uc *UntrackedCmd) PID() int {
	uc.state.mu.Lock()
	defer uc.state.mu.Unlock()
	return uc.state.info.PID
}

// Status returns the current state of the background command.
func (uc *UntrackedCmd) Status() command.Status {
	uc.state.mu.Lock()
	defer uc.state.mu.Unlock()
	return uc.state.info.Status
}

func (uc *UntrackedCmd) Kill() {
	uc.state.killGroup()
}

func (uc *UntrackedCmd) Done() <-chan struct{} { return uc.state.done }

// OutputResult returns bounded immutable evidence without advancing a cursor.
func (uc *UntrackedCmd) OutputResult() command.Result {
	return uc.state.outputExcerpt(uc.Info())
}

func (uc *UntrackedCmd) ReadOutputLimit(sinceByte, maxBytes int) (out string, nextByte, totalBytes int) {
	if sinceByte < 0 {
		sinceByte = 0
	}
	maxBytes = normalizeOutputLimit(maxBytes)
	uc.state.outputMu.Lock()
	total := uc.state.output.Len()
	if sinceByte >= total {
		uc.state.outputMu.Unlock()
		return "", total, total
	}
	end := min(total, sinceByte+maxBytes)
	out = string(uc.state.output.Bytes()[sinceByte:end])
	uc.state.outputMu.Unlock()
	return out, end, total
}

func (uc *UntrackedCmd) ReadOutput(sinceByte int) (string, int) {
	out, next, _ := uc.ReadOutputLimit(sinceByte, DefaultOutputChunkBytes)
	return out, next
}

func (uc *UntrackedCmd) Info() AsyncCmdInfo {
	uc.state.mu.Lock()
	info := uc.state.info
	uc.state.mu.Unlock()
	uc.state.outputMu.Lock()
	info.OutputBytes = uc.state.output.Len()
	uc.state.outputMu.Unlock()
	info.computeDuration()
	return info
}

// NextAutoHandle allocates the next manager-unique handle for a command
// promoted out of synchronous execution. Handles are never reused, so a
// promoted command stays addressable for the lifetime of the manager.
func (m *AsyncCommandManager) NextAutoHandle() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.nextAutoHandleLocked()
}

func (m *AsyncCommandManager) nextAutoHandleLocked() string {
	for {
		m.autoCounter++
		handle := fmt.Sprintf("auto-%d", m.autoCounter)
		if _, ok := m.commands[handle]; ok {
			continue
		}
		if m.reserved[handle] {
			continue
		}
		return handle
	}
}

func (m *AsyncCommandManager) Promote(uc *UntrackedCmd, handle string) (*AsyncCmdInfo, error) {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		uc.Kill()
		<-uc.Done()
		return nil, errors.New("async command manager is closing")
	}
	if _, ok := m.commands[handle]; ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("async command handle %q already in use; kill it first or use a different handle", handle)
	}
	uc.state.mu.Lock()
	uc.state.info.Handle = handle
	uc.state.mu.Unlock()
	m.commands[handle] = uc.state
	m.mu.Unlock()

	if m.logger != nil {
		m.logger.Info("ASYNC", "promote", "handle", handle, "pid", uc.state.info.PID)
	}

	// A command can settle between the caller's running check and registration;
	// its settle goroutine then saw it untracked. Report it now instead.
	m.notifySettled(uc.state)

	uc.state.mu.Lock()
	info := uc.state.info
	uc.state.mu.Unlock()
	uc.state.outputMu.Lock()
	info.OutputBytes = uc.state.output.Len()
	uc.state.outputMu.Unlock()
	info.computeDuration()
	return &info, nil
}

func (m *AsyncCommandManager) Running() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	states := make([]*asyncCmdState, 0, len(m.commands))
	for _, state := range m.commands {
		states = append(states, state)
	}
	m.mu.Unlock()
	for _, state := range states {
		state.mu.Lock()
		running := state.info.Status == AsyncRunning
		state.mu.Unlock()
		if running {
			return true
		}
	}
	return false
}

// CloseAndWait prevents command processes from surviving their owning session.
func (m *AsyncCommandManager) CloseAndWait() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closing = true
	m.mu.Unlock()
	m.startWg.Wait()
	m.mu.Lock()
	states := make([]*asyncCmdState, 0, len(m.commands))
	for _, state := range m.commands {
		states = append(states, state)
	}
	for _, state := range m.tasks {
		states = append(states, state)
	}
	m.mu.Unlock()
	for _, state := range states {
		state.killGroup()
	}
	for _, state := range states {
		<-state.done
	}
}
