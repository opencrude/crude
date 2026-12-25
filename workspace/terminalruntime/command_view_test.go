package terminalruntime

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/internal/terminalvt"
	"crude/workspace/commandrun"
)

type commandViewSource struct {
	mu      sync.Mutex
	data    []byte
	info    commandrun.Info
	changed chan struct{}
	err     error
}

func (s *commandViewSource) ObserveAsyncOutput(ref commandrun.Ref, start, count int) ([]byte, int, commandrun.Info, <-chan struct{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, 0, commandrun.Info{}, nil, s.err
	}
	if ref != s.info.Ref() {
		return nil, 0, commandrun.Info{}, nil, commandrun.ErrAsyncCommandReplaced
	}
	return append([]byte(nil), s.data[min(start, len(s.data)):min(start+count, len(s.data))]...), len(s.data), s.info, s.changed, nil
}

func (s *commandViewSource) ReadAsyncLog(commandrun.Ref, string, int, int, bool) (commandrun.OutputPage, error) {
	return commandrun.OutputPage{}, errors.New("test source has no logs")
}

func TestCommandViewDetachRetiresOnlyDrainedFence(t *testing.T) {
	service, _ := testTerminalService(t)
	source := &commandViewSource{info: commandrun.Info{Handle: "build", Command: "build", PID: 3, StartedAt: time.Now()}}
	owner := Controller{"window", 1}
	open := func(ctx context.Context) (Info, error) {
		return service.OpenCommandView(ctx, owner, source, source.info.Ref(), 60, 12)
	}
	old, cancel := context.WithCancel(t.Context())
	first := service.BeginDetach(owner)
	cancel()
	second := service.BeginDetach(owner)
	first()
	if _, err := open(t.Context()); err == nil {
		t.Fatal("an old release cleared the new detach fence")
	}
	second()
	if len(service.detached) != 0 {
		t.Fatal("drained attachment still retained")
	}
	if _, err := open(old); !errors.Is(err, context.Canceled) {
		t.Fatalf("old private open crossed detach: %v", err)
	}
	info, err := open(t.Context())
	if err != nil {
		t.Fatalf("reattached viewer rejected: %v", err)
	}
	service.Detach(owner)
	if _, err := service.Rows(info.ID, terminalvt.RowRequest{Start: -1}); err == nil {
		t.Fatal("detach left the private viewer readable")
	}
}

func TestCommandViewSourceRemovalKeepsAlreadyDisplayedOutput(t *testing.T) {
	service, _ := testTerminalService(t)
	source := &commandViewSource{
		info:    commandrun.Info{Handle: "build", Command: "first\r\nsecond", PID: 3, StartedAt: time.Now(), Status: commandrun.AsyncRunning},
		changed: make(chan struct{}),
		data:    []byte("accepted output\n"),
	}
	info, err := service.OpenCommandView(t.Context(), Controller{"reader", 1}, source, source.info.Ref(), 50, 6)
	if err != nil {
		t.Fatal(err)
	}
	dirty, unsubscribe, err := service.Subscribe(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	removed := false
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		p, err := service.Rows(info.ID, terminalvt.RowRequest{Start: -1})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(terminalText(p), "accepted output") {
			if !removed {
				source.mu.Lock()
				source.err = commandrun.ErrAsyncCommandNotFound
				close(source.changed)
				source.mu.Unlock()
				removed = true
			} else if !p.Info.Alive {
				if p.Error != "" || strings.Contains(terminalText(p), "�") {
					t.Fatal("source loss hid accepted evidence or CRLF corrupted the echoed command")
				}
				service.Close(info.ID) // closes and joins even after source removal
				return
			}
		}
		select {
		case <-dirty:
		case <-deadline.C:
			t.Fatal("source removal did not settle the viewer")
		}
	}
}

func (s *commandViewSource) write(text string, done bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data = append(s.data, text...)
	if done {
		s.info.Status = commandrun.AsyncCompleted
	}
	close(s.changed)
	s.changed = make(chan struct{})
}

func TestCommandViewUsesTerminalStreamAndOwnsOnlyPresentation(t *testing.T) {
	service, sink := testTerminalService(t)
	source := &commandViewSource{info: commandrun.Info{Handle: "build", Command: "build --all\nverify", PID: 42, StartedAt: time.Now(), Status: commandrun.AsyncRunning}, changed: make(chan struct{})}
	owner := Controller{ClientID: "shell", Epoch: 1}
	info, err := service.OpenCommandView(t.Context(), owner, source, source.info.Ref(), 60, 12)
	if err != nil {
		t.Fatal(err)
	}
	dirty, unsubscribe, err := service.Subscribe(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	observe := func(want string, alive bool) Projection {
		t.Helper()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for {
			p, err := service.StreamRows(info.ID, terminalvt.RowRequest{Start: -1})
			if err != nil {
				t.Fatal(err)
			}
			if p.Info.Alive == alive && strings.Contains(terminalText(p), want) {
				return p
			}
			select {
			case <-dirty:
			case <-timer.C:
				t.Fatalf("missing %q: %s", want, terminalText(p))
			}
		}
	}
	source.write("\x1b[31mred\x1b[0m\nprogress 10%\rprogress 90%\n", false)
	p := observe("progress 90%", true)
	// The whole command opens the stream like a shell prompt; output follows.
	rows := strings.Split(terminalText(p), "\n")
	for i := range rows {
		rows[i] = strings.TrimRight(rows[i], " ")
	}
	if p.Info.Title != source.info.Command || len(rows) < 4 || strings.Join(rows[:4], "\n") != "$ build --all\n> verify\nred\nprogress 90%" || strings.Contains(terminalText(p), "progress 10%") {
		t.Fatalf("command prompt or carriage-return output is wrong: %q", rows)
	}
	if !p.Grid.Cells[2][0].FG.Explicit {
		t.Fatal("command ANSI color did not reach the terminal engine")
	}
	if len(service.manager.List()) != 0 {
		t.Fatal("a viewer created an interactive terminal")
	}
	lease, err := service.Acquire(info.ID, owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Key(lease, terminalvt.Key{Text: "x"}); !errors.Is(err, ErrControl) {
		t.Fatal("a passive viewer accepted input")
	}
	if err := service.CheckViewer(info.ID, Controller{"other", 1}); !errors.Is(err, ErrControl) {
		t.Fatal("a peer attachment can read a private view")
	}
	source.write("\x1b]52;c;c2VjcmV0\x07\x1b[6nfinal\n", true)
	observe("final", false)
	if err := service.Resize(lease, 80, 14); err != nil {
		t.Fatalf("finished output cannot be resized: %v", err)
	}
	sink.mu.Lock()
	if len(sink.msgs) != 0 {
		t.Error("read-only output emitted clipboard or terminal effects")
	}
	sink.mu.Unlock()
	service.Detach(Controller{"shell", 2})
	if _, err := service.Rows(info.ID, terminalvt.RowRequest{Start: -1}); err != nil {
		t.Fatal("a different attachment epoch closed the view")
	}
	service.Detach(owner)
	if _, err := service.Rows(info.ID, terminalvt.RowRequest{Start: -1}); err == nil {
		t.Fatal("detach retained the view")
	}
	if _, err := service.OpenCommandView(context.Background(), owner, source, source.info.Ref(), 60, 12); err == nil {
		t.Fatal("a late open revived a detached owner")
	}
}

func TestCommandViewLongCommandSharesOutputScrollback(t *testing.T) {
	service, _ := testTerminalService(t)
	command := "echo first\r\n\r\n" + strings.Repeat("echo middle\r\n", 18) + "echo final\x1b[2J"
	source := &commandViewSource{info: commandrun.Info{
		Handle: "build", Command: command, PID: 42, StartedAt: time.Now(), Status: commandrun.AsyncRunning,
	}, changed: make(chan struct{})}
	info, err := service.OpenCommandView(t.Context(), Controller{ClientID: "shell", Epoch: 1}, source, source.info.Ref(), 40, 6)
	if err != nil {
		t.Fatal(err)
	}
	if info.Title != command {
		t.Fatal("Copy command would lose the original bytes")
	}
	source.write("process output\n", true)
	dirty, release, err := service.Subscribe(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		tail, err := service.Rows(info.ID, terminalvt.RowRequest{Start: -1})
		if err != nil {
			t.Fatal(err)
		}
		if !tail.Info.Alive {
			text := terminalText(tail)
			if !strings.Contains(text, "> echo final�[2J") || !strings.Contains(text, "process output") {
				t.Fatalf("the terminal did not show the end of the command before its output: %q", text)
			}
			break
		}
		select {
		case <-dirty:
		case <-deadline.C:
			t.Fatal("the output stream did not finish")
		}
	}
	head, err := service.Rows(info.ID, terminalvt.RowRequest{Start: 0})
	if err != nil || !strings.HasPrefix(terminalText(head), "$ echo first") || strings.Contains(terminalText(head), "process output") {
		t.Fatalf("scrolling to the top did not show the start of the command: %q, %v", terminalText(head), err)
	}
}
