package shellaccess

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"sync"
	"time"

	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/internal/elevation"
	"crude/types/usertext"
	"crude/workspace/commandrun"
	"crude/workspace/terminalruntime"
)

// One stream per process. The first frame holds its launch or PID. Remaining
// frames carry bytes, window sizes and the final wait result. Reset kills the
// exact native tree. The shared mux bounds buffering and detects peer loss.
const (
	dataFrame byte = iota
	resizeFrame
	exitFrame
)

// stopWait bounds the confirmation of a stop. A reader has readWait of it to
// take the last output; after that the rest is dropped, because unread output
// must not hold back the confirmation.
const (
	stopWait = 5 * time.Second
	readWait = time.Second
)

type reply struct {
	PID, Code int
	Error     *coreprotocol.Fault
}
type grant struct {
	*corewire.Mux
	terminalOnly bool
}

func send(s corewire.Stream, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return corewire.WriteMessage(s, b)
}
func receive(r *corewire.Reader, v any) error {
	b, err := r.Next()
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
func (g *grant) Start(ctx context.Context, spec elevation.Launch) (elevation.Process, error) {
	if g.terminalOnly && spec.Cols == 0 {
		return nil, usertext.InputError("Access is for a terminal only.")
	}
	// Another account must never receive this user's environment, custom
	// shell, command arguments or private working directory.
	if g.terminalOnly {
		spec = elevation.Launch{Cols: spec.Cols, Rows: spec.Rows, TTY: true, Interactive: true}
	}
	s, err := g.OpenStream(ctx, corewire.ClassInteractive)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stop()
	reader := corewire.NewReader(s, 1<<20)
	var resp reply
	if err = send(s, spec); err == nil {
		err = receive(reader, &resp)
	}
	if err != nil || resp.PID <= 0 || ctx.Err() != nil {
		_ = s.Close()
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if resp.Error == nil {
			return nil, corewire.ErrProtocol
		}
		return nil, resp.Error
	}
	r, w := io.Pipe()
	p := &process{PipeReader: r, pid: resp.PID, stream: s, done: make(chan struct{})}
	go p.drain(reader, w)
	return p, nil
}

type process struct {
	*io.PipeReader
	pid, code int
	err       error
	done      chan struct{}
	stream    corewire.Stream
	write     sync.Mutex
	close     sync.Once
}

func (p *process) drain(reader *corewire.Reader, w *io.PipeWriter) {
	defer close(p.done)
	defer func() { _ = w.Close() }()
	defer func() { _ = p.stream.Close() }()
	for {
		frame, err := reader.Next()
		if err != nil || len(frame) == 0 {
			p.err = usertext.InputError("The approved shell disconnected. Check the command before you try again.")
			return
		}
		switch frame[0] {
		case dataFrame:
			_, _ = w.Write(frame[1:]) // fails only after Close, when nobody reads
		case exitFrame:
			var result reply
			if p.err = json.Unmarshal(frame[1:], &result); p.err == nil {
				p.code = result.Code
				if result.Error != nil {
					p.err = result.Error
				}
			}
			_ = p.stream.CloseWrite()
			return
		default:
			p.err = corewire.ErrProtocol
			return
		}
	}
}
func (p *process) Pid() int           { return p.pid }
func (p *process) Wait() (int, error) { <-p.done; return p.code, p.err }
func (p *process) Write(b []byte) (int, error) {
	p.write.Lock()
	defer p.write.Unlock()
	if err := corewire.WriteMessage(p.stream, append([]byte{dataFrame}, b...)); err != nil {
		return 0, err
	}
	return len(b), nil
}
func (p *process) SetSize(cols, rows int) error {
	p.write.Lock()
	defer p.write.Unlock()
	buf := binary.BigEndian.AppendUint32([]byte{resizeFrame}, uint32(cols))
	return corewire.WriteMessage(p.stream, binary.BigEndian.AppendUint32(buf, uint32(rows)))
}

// Close ends the input, which makes the helper stop the exact process tree
// and report its exit, so the stop is confirmed and not assumed. A helper that
// does not answer loses the stream, and with it the tree.
func (p *process) Close() error {
	p.close.Do(func() {
		go func() {
			_ = p.stream.CloseWrite()
			select {
			case <-p.done:
				return
			case <-time.After(readWait):
				_ = p.PipeReader.Close()
			}
			select {
			case <-p.done:
			case <-time.After(stopWait - readWait):
				_ = p.stream.Close()
			}
		}()
	})
	return nil
}

func serve(m *corewire.Mux, account string) {
	var work sync.WaitGroup
	defer work.Wait()
	defer func() { _ = m.Close() }()
	for {
		s, err := m.AcceptStream(context.Background())
		if err != nil {
			return
		}
		work.Go(func() { serveProcess(s, account) })
	}
}
func serveProcess(s corewire.Stream, account string) {
	defer func() { _ = s.Close() }()
	reader := corewire.NewReader(s, corewire.MaxMessage)
	var spec elevation.Launch
	if receive(reader, &spec) != nil {
		return
	}
	var proc elevation.Process
	var err error
	if spec.Cols > 0 && spec.Rows > 0 {
		spec.Cols, spec.Rows = terminalruntime.NormalizeSize(spec.Cols, spec.Rows)
		if account != "" {
			spec = accountShell(spec, account)
		}
		proc, err = terminalruntime.StartAuthorized(spec)
	} else if account == "" {
		proc, err = commandrun.StartAuthorized(spec)
	} else {
		err = usertext.InputError("Access is for a terminal only.")
	}
	if err != nil {
		_ = send(s, reply{Error: coreprotocol.NewFault("", err)})
		_ = s.CloseWrite()
		_, _ = reader.Next()
		return
	}
	closeProcess := sync.OnceFunc(func() { _ = proc.Close() })
	defer closeProcess()
	if send(s, reply{PID: proc.Pid()}) != nil {
		return
	}
	inputDone := make(chan struct{})
	go func() {
		defer close(inputDone)
		for {
			b, err := reader.Next()
			if err != nil || len(b) == 0 {
				closeProcess()
				return
			}
			switch b[0] {
			case dataFrame:
				_, err = io.Copy(proc, bytes.NewReader(b[1:]))
			case resizeFrame:
				if len(b) != 9 {
					err = corewire.ErrProtocol
				} else {
					cols, rows := terminalruntime.NormalizeSize(int(binary.BigEndian.Uint32(b[1:])), int(binary.BigEndian.Uint32(b[5:])))
					err = proc.SetSize(cols, rows)
				}
			default:
				err = corewire.ErrProtocol
			}
			if err != nil {
				closeProcess()
				return
			}
		}
	}()
	// Even a child blocked writing to a full terminal must stop on disconnect.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-s.Done():
			closeProcess()
		case <-stop:
		}
	}()
	buf := make([]byte, 32<<10)
	for {
		n, e := proc.Read(buf[1:])
		if n > 0 && corewire.WriteMessage(s, buf[:n+1]) != nil {
			closeProcess()
			break
		}
		if e != nil {
			break
		}
	}
	code, err := proc.Wait()
	result := reply{Code: code}
	if err != nil {
		result.Error = coreprotocol.NewFault("", err)
	}
	raw, _ := json.Marshal(result)
	_ = corewire.WriteMessage(s, append([]byte{exitFrame}, raw...))
	_ = s.CloseWrite()
	<-inputDone
}
