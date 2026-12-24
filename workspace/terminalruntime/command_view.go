package terminalruntime

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"crude/internal/terminalvt"
	"crude/workspace/commandrun"
)

// CommandOutputSource observes captured output without consuming the agent's
// cursor. changed belongs to the same snapshot, not a later subscription.
type CommandOutputSource interface {
	ObserveAsyncOutput(commandrun.Ref, int, int) ([]byte, int, commandrun.Info, <-chan struct{}, error)
	ReadAsyncLog(commandrun.Ref, string, int, int, bool) (commandrun.OutputPage, error)
}

// commandView is a private, read-only terminal resource. It reuses the PTY's
// grid stream, row paging and input sequencing; its lease permits only resize.
// No command output can write to the command, clipboard or shell title.
type commandView struct {
	owner  Controller
	info   Info // protected by Service.mu
	cancel context.CancelFunc
	done   chan struct{}
}

var commandViewSequence atomic.Uint64

// OpenCommandView opens a read-only view over an already admitted command.
func (s *Service) OpenCommandView(ctx context.Context, owner Controller, source CommandOutputSource, ref commandrun.Ref, cols, rows int) (Info, error) {
	_, _, info, _, err := source.ObserveAsyncOutput(ref, 0, 1)
	if err != nil {
		return Info{}, err
	}
	cols, rows = NormalizeSize(cols, rows)
	engine, err := terminalvt.New(terminalvt.Options{Cols: cols, Rows: rows, ScrollbackLines: s.manager.Settings().ScrollbackLines})
	if err != nil {
		return Info{}, err
	}
	id := fmt.Sprintf("command-output-%d", commandViewSequence.Add(1))
	lifetime, cancel := context.WithCancel(context.Background())
	view := &commandView{owner: owner, cancel: cancel, done: make(chan struct{}), info: Info{
		ID: id, Name: "Output · " + ref.Handle, Title: info.Command, CWD: info.CWD,
		PID: ref.PID, Cols: cols, Rows: rows, Alive: true,
	}}
	// The whole command opens the stream as if typed at a shell prompt, so the
	// view reads and scrolls like a real terminal. The exact command bytes
	// also travel with the open receipt for Copy command.
	engine.Feed(commandPrompt(info.Command))
	if info.Status == commandrun.AsyncRunning {
		view.info.Name += " · No output yet"
	}
	resource := &terminalResource{engine: engine, command: view, generation: 1}
	s.mu.Lock()
	count := 0
	for _, item := range s.items {
		if item.command != nil && item.command.owner == owner {
			count++
		}
	}
	if ctx.Err() != nil || s.closed || s.idleFenced || s.detached[owner] != 0 || owner.ClientID == "" || owner.Epoch == 0 || count >= 8 {
		s.mu.Unlock()
		cancel()
		engine.Close()
		if ctx.Err() != nil {
			return Info{}, ctx.Err()
		}
		return Info{}, errors.New("cannot open another output window; close an output window and try again")
	}
	s.items[id] = resource
	out := view.info
	// Register the producer before releasing the owner lock. CloseAll joins
	// it, and Detach cancels it without waiting on the workspace actor.
	s.commandWorkers.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.commandWorkers.Done()
		defer close(view.done)
		s.followCommand(lifetime, id, resource, source, ref, info.LogFiles)
	}()
	return out, nil
}

// commandPrompt shows a command as typed at a shell: "$ " before the first
// line and "> " before each continuation line. Control characters show as
// U+FFFD, so command text cannot act on the terminal.
func commandPrompt(command string) []byte {
	command = strings.TrimSuffix(strings.ReplaceAll(command, "\r\n", "\n"), "\n")
	var b strings.Builder
	first := true
	for line := range strings.SplitSeq(command, "\n") {
		if first {
			b.WriteString("$ ")
			first = false
		} else {
			b.WriteString("> ")
		}
		for _, r := range line {
			if r != '\t' && (r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0) {
				r = '\uFFFD'
			}
			b.WriteRune(r)
		}
		b.WriteString("\r\n")
	}
	return []byte(b.String())
}

type commandLogView struct {
	name   string
	cursor int
	failed bool
}

func (s *Service) followCommand(ctx context.Context, id string, r *terminalResource, source CommandOutputSource, ref commandrun.Ref, names []string) {
	logs := make([]commandLogView, len(names))
	for i, name := range names {
		logs[i].name = name
	}
	// Console writes already signal the viewer. Only an open viewer with
	// declared files checks them, also covering writes from a WSL guest.
	var wake <-chan time.Time
	if len(logs) > 0 {
		ticker := time.NewTicker(120 * time.Millisecond)
		defer ticker.Stop()
		wake = ticker.C
	}
	limit := commandrun.MaxOutputChunkBytes / (len(logs) + 1)
	cursor, previousCR, seenOutput := 0, false, false
	lastSource := ""
	for ctx.Err() == nil {
		raw, total, info, changed, err := source.ObserveAsyncOutput(ref, cursor, limit)
		var data []byte
		appendSource := func(name string, chunk []byte, restart bool) {
			if len(chunk) == 0 {
				return
			}
			if len(logs) > 0 && (name != lastSource || restart) {
				data = append(data, "\r\n["+name+"]\r\n"...)
				previousCR = false
				lastSource = name
			}
			// These streams lack the PTY's ONLCR line discipline. Preserve
			// CRLF and carriage-return progress across successive reads.
			for _, ch := range chunk {
				if ch == '\n' && !previousCR {
					data = append(data, '\r')
				}
				data = append(data, ch)
				previousCR = ch == '\r'
			}
		}
		appendSource("Console", raw, false)
		cursor += len(raw)
		more := cursor < total
		for i := range logs {
			if err != nil || ctx.Err() != nil {
				break
			}
			log := &logs[i]
			if log.failed {
				continue
			}
			page, logErr := source.ReadAsyncLog(ref, log.name, log.cursor, limit, false)
			var chunk []byte
			if logErr == nil && page.OutputEncoding == "base64" {
				chunk, logErr = base64.StdEncoding.DecodeString(page.Output)
			} else if logErr == nil {
				chunk = []byte(page.Output)
			}
			if logErr != nil {
				appendSource(log.name, []byte("Cannot read this log.\n"), false)
				log.failed = true
				continue
			}
			appendSource(log.name, chunk, page.SinceByte < log.cursor)
			log.cursor = page.NextByte
			more = more || page.HasMore
		}
		ended := err != nil || info.Status != commandrun.AsyncRunning && !more
		s.mu.Lock()
		if s.items[id] != r || ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		if len(data) > 0 {
			r.engine.Feed(data) // all OSC/query effects are deliberately inert
			if !seenOutput {
				r.command.info.Name = "Output · " + ref.Handle + " · Running"
				seenOutput = true
			}
		}
		if ended {
			r.command.info.Alive = false
			r.command.info.ExitCode, r.command.info.ExitErr = info.ExitCode, info.Error
			status := "Finished"
			if !seenOutput {
				status = "No output"
			}
			if info.Status == commandrun.AsyncKilled {
				status = "Stopped"
			}
			if info.Status == commandrun.AsyncFailed {
				status = fmt.Sprintf("Failed · exit %d", info.ExitCode)
			}
			if info.Uncertain {
				status = "Outcome unknown"
			}
			if info.TimedOut {
				status = "Time limit reached"
			}
			if err != nil {
				status = "Output unavailable"
			}
			r.command.info.Name = "Output · " + ref.Handle + " · " + status
			if err != nil {
				// Losing the source stops updates, not access to the output
				// already captured. Do not cover it with an error surface.
				r.command.info.ExitErr = "Command output is no longer available. Close this window."
			}
		}
		if len(data) > 0 || ended {
			r.generation++
			s.notify(r)
		}
		s.mu.Unlock()
		if ended {
			return
		}
		if more {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-wake:
		}
	}
}

// CheckViewer fences private mirrors to the attachment that opened them. PTYs
// remain readable by every attached shell, as before.
func (s *Service) CheckViewer(id string, owner Controller) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.items[id]
	if r != nil && r.command != nil && r.command.owner != owner {
		return ErrControl
	}
	return nil
}
