package commandrun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"crude/internal/elevation"
	"crude/types/usertext"
)

// Access returns the live shell grant and its generation. Ownership is with
// the command manager, not a turn, shell attachment or tab.
func (m *Manager) Access() (elevation.Grant, uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.grant, m.rightsGeneration
}

// ChangeAccess consumes a fresh grant or revokes the exact displayed one.
// A late OS response cannot replace a newer decision or reopen a closed agent.
func (m *Manager) ChangeAccess(expected uint64, grant elevation.Grant) error {
	m.mu.Lock()
	if m.closing || expected != m.rightsGeneration || grant != nil && m.grant != nil {
		m.mu.Unlock()
		if grant != nil {
			_ = grant.Close()
		}
		return usertext.InputError("The agent or its access changed. Check the agent before you try again.")
	}
	old := m.replaceAccessLocked(grant)
	m.mu.Unlock()
	if old != nil {
		return old.Close()
	}
	return nil
}

// EndAccess fences outstanding OS replies before the session can publish a
// replacement root. The caller releases the detached grant outside its locks.
func (m *Manager) EndAccess() elevation.Grant {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rightsOwner = ""
	return m.replaceAccessLocked(nil)
}

func (m *Manager) replaceAccessLocked(grant elevation.Grant) elevation.Grant {
	old := m.grant
	if grant == nil {
		m.accessAccounts = nil
	}
	if p := m.accessPrompt; p != nil {
		m.accessPrompt = nil
		p.decision <- false
	}
	m.grant = grant
	m.rightsGeneration++
	return old
}

// The manager and the authorized helper share this launch path. Both bind
// the suspended process before resuming it and drain output at exit.
func startOwned(cmd *exec.Cmd, interactive, tty bool, out io.Writer) (*ownedCommandTree, io.WriteCloser, <-chan struct{}, error) {
	var input io.WriteCloser
	var done <-chan struct{}
	var err error
	if interactive {
		input, done, err = startInteractiveProcess(cmd, tty, out)
	} else {
		err = cmd.Start()
	}
	if err != nil {
		return nil, nil, nil, err
	}
	yieldCPU(cmd)
	tree, err := ownProcessTree(cmd)
	if err == nil {
		err = resumeOwnedProcess(cmd)
	}
	if err != nil {
		if tree != nil {
			_ = tree.kill()
			tree.close()
		} else {
			_ = cancelProcess(cmd)
		}
		_ = cmd.Wait()
		if input != nil {
			_ = input.Close()
		}
		if done != nil {
			<-done
		}
		return nil, nil, nil, err
	}
	return tree, input, done, nil
}

type processExit int

func (e processExit) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e processExit) ExitCode() int { return int(e) }

func (st *asyncCmdState) launch(ctx context.Context, grant elevation.Grant, interactive *InteractiveOptions) (<-chan struct{}, error) {
	cmd := st.cmd
	tty := interactive != nil && interactive.TTY
	if interactive != nil {
		st.interactionLease = make(chan struct{}, 1)
	}
	var done <-chan struct{}
	var tree *ownedCommandTree
	if grant == nil {
		var err error
		tree, st.input, done, err = startOwned(cmd, interactive != nil, tty, st)
		if err != nil {
			return nil, err
		}
		st.info.PID = cmd.Process.Pid
	} else {
		proc, err := grant.Start(ctx, elevation.Launch{Path: cmd.Path, Args: cmd.Args[1:], Dir: cmd.Dir, Env: cmd.Environ(), Interactive: interactive != nil, TTY: tty})
		if err != nil {
			return nil, err
		}
		st.info.PID = proc.Pid()
		if interactive != nil {
			st.input = proc
		}
		stop := context.AfterFunc(ctx, func() { _ = proc.Close(); st.killGroup() })
		tree = &ownedCommandTree{kill: proc.Close, close: func() { stop(); _ = proc.Close() }, wait: func() error {
			if _, err := io.Copy(st, proc); err != nil {
				return &CommandTreeUnverifiedError{Err: err}
			}
			code, err := proc.Wait()
			if errors.Is(err, elevation.ErrAccessEnded) {
				return err
			}
			if err != nil {
				return &CommandTreeUnverifiedError{Err: err}
			}
			if code != 0 {
				return processExit(code)
			}
			return nil
		}}
	}
	st.mu.Lock()
	st.tree = tree
	st.mu.Unlock()
	cleanup := st.cleanup
	st.cleanup = func() {
		if st.input != nil {
			_ = st.input.Close()
		}
		tree.close()
		cleanup()
	}
	return done, nil
}

// StartAuthorized runs in the OS-authorized helper. It never accepts a PID
// from the caller: the process tree it starts is its only stop target.
func StartAuthorized(spec elevation.Launch) (elevation.Process, error) {
	cmd := setProcessGroupCmd(context.Background(), spec.Path, spec.Args...)
	cmd.Dir, cmd.Env = spec.Dir, spec.Env
	r, w := io.Pipe()
	cmd.Stdout, cmd.Stderr = w, w
	tree, input, output, err := startOwned(cmd, spec.Interactive, spec.TTY, w)
	if err != nil {
		_ = r.Close()
		_ = w.Close()
		return nil, err
	}
	p := &authorizedProcess{PipeReader: r, pid: cmd.Process.Pid, input: input, tree: tree, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		err := tree.wait()
		if output != nil {
			select {
			case <-output:
			case <-time.After(commandPipeGrace):
			}
		}
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			p.code = exit.ExitCode()
		} else {
			p.err = err
		}
		_ = w.Close()
		tree.close()
	}()
	return p, nil
}

type authorizedProcess struct {
	*io.PipeReader
	pid, code int
	err       error
	done      chan struct{}
	tree      *ownedCommandTree
	input     io.WriteCloser
	once      sync.Once
}

func (p *authorizedProcess) Pid() int               { return p.pid }
func (p *authorizedProcess) Wait() (int, error)     { <-p.done; return p.code, p.err }
func (p *authorizedProcess) SetSize(int, int) error { return errors.ErrUnsupported }
func (p *authorizedProcess) Write(data []byte) (int, error) {
	if p.input == nil {
		return 0, io.ErrClosedPipe
	}
	return p.input.Write(data)
}
func (p *authorizedProcess) Close() error {
	p.once.Do(func() {
		_ = p.PipeReader.Close()
		_ = p.tree.kill()
		if p.input != nil {
			_ = p.input.Close()
		}
	})
	return nil
}
