package commandrun

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"sync"
	"unicode/utf8"
)

// A session can retain many large commands. Share one anonymous file instead
// of pinning one descriptor per command. File offsets, never paths or command
// handles, name its extents. Only the command's writer allocates new extents.
const captureExtent = 1 << 20

type captureStore struct {
	mu     sync.Mutex
	file   *os.File
	next   int64
	free   []int64
	closed bool
}

func (s *captureStore) allocate(dir string) (*os.File, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, 0, os.ErrClosed
	}
	if s.file == nil {
		file, err := newCaptureFile(dir)
		if err != nil {
			return nil, 0, err
		}
		s.file = file
	}
	if n := len(s.free); n != 0 {
		offset := s.free[n-1]
		s.free = s.free[:n-1]
		return s.file, offset, nil
	}
	offset := s.next
	s.next += captureExtent
	return s.file, offset, nil
}

func (s *captureStore) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.file != nil {
		_ = s.file.Close()
		s.file = nil
	}
	s.free = nil
}

// spill.mu protects the extent index and keeps Cleanup from reusing a range
// while a detached page read is in flight. No command, status or manager lock
// is held during disk I/O.
type spill struct {
	mu      sync.RWMutex
	file    *os.File
	extents []int64
}

func (p *spill) write(store *captureStore, dir string, start int, data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pos := start
	for len(data) != 0 {
		index, within := pos/captureExtent, pos%captureExtent
		if index == len(p.extents) {
			file, offset, err := store.allocate(dir)
			if err != nil {
				return pos - start, err
			}
			p.file = file
			p.extents = append(p.extents, offset)
		}
		n, err := p.file.WriteAt(data[:min(len(data), captureExtent-within)], p.extents[index]+int64(within))
		pos += n
		if err != nil {
			return pos - start, err
		}
		data = data[n:]
	}
	return pos - start, nil
}

func (p *spill) release(store *captureStore) {
	p.mu.Lock()
	defer p.mu.Unlock()
	store.mu.Lock()
	if !store.closed {
		store.free = append(store.free, p.extents...)
	}
	store.mu.Unlock()
	p.file, p.extents = nil, nil
}

// An immutable prefix. Once published, bytes at these offsets never change.
type captureView struct {
	memory []byte
	spill  *spill
	size   int
	err    error
}

func (st *asyncCmdState) captureLocked() captureView {
	return captureView{st.output.Bytes(), st.spill, st.output.Len() + st.spilled, st.captureErr}
}

func (v captureView) read(start, end int) ([]byte, error) {
	if v.spill == nil {
		return v.memory[start:end:end], nil
	}
	p := v.spill
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.file == nil {
		return nil, os.ErrClosed
	}
	out := make([]byte, end-start)
	for pos := start; pos < end; {
		within := pos % captureExtent
		n, err := p.file.ReadAt(out[pos-start:pos-start+min(end-pos, captureExtent-within)], p.extents[pos/captureExtent]+int64(within))
		if err != nil {
			return nil, err
		}
		pos += n
	}
	return out, nil
}

func (st *asyncCmdState) releaseCapture() {
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	st.released = true
	if st.spill != nil {
		st.spill.release(st.store)
	}
}

// The native session cursor reports binary output if any byte in its *new*
// interval is invalid, and a rune count for truncated text. Count as the pipe
// drains so a read never scans a large omitted range on disk. A partial rune
// may straddle writes but cannot straddle two separate session results.
type captureText struct {
	runes   int
	invalid bool
	partial [utf8.UTFMax]byte
	used    int
}

func (c *captureText) add(data []byte) {
	if c.invalid {
		return
	}
	for c.used != 0 && len(data) > 0 {
		c.partial[c.used] = data[0]
		c.used++
		data = data[1:]
		if utf8.FullRune(c.partial[:c.used]) {
			if !utf8.Valid(c.partial[:c.used]) {
				c.invalid = true
				return
			}
			c.runes++
			c.used = 0
		}
	}
	if len(data) == 0 {
		return
	}
	start := len(data) - 1
	for start > 0 && start > len(data)-utf8.UTFMax && !utf8.RuneStart(data[start]) {
		start--
	}
	if !utf8.FullRune(data[start:]) {
		c.used = copy(c.partial[:], data[start:])
		data = data[:start]
	}
	c.invalid = !utf8.Valid(data)
	c.runes += utf8.RuneCount(data)
}

// Write serializes producers, but publishes only committed prefixes under
// outputMu. A disk fault must not close a child's pipe or stop draining a PTY:
// retain the last contiguous prefix and report incomplete evidence at settlement.
func (st *asyncCmdState) Write(data []byte) (int, error) {
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	if st.released || st.captureErr != nil {
		return len(data), nil
	}
	st.outputMu.Lock()
	v := st.captureLocked()
	if len(data) <= DefaultOutputChunkBytes-v.size {
		n, err := st.output.Write(data)
		st.signalOutputLocked()
		st.outputMu.Unlock()
		return n, err
	}
	st.outputMu.Unlock()
	p := v.spill
	var err error
	if len(data) > math.MaxInt-v.size {
		err = errors.New("command output exceeds the addressable size")
	} else if p == nil {
		p = new(spill)
		if _, err = p.write(st.store, st.tempDir, 0, v.memory); err != nil {
			p.release(st.store)
			p = nil
		}
	}
	var n int
	if err == nil {
		n, err = p.write(st.store, st.tempDir, v.size, data)
	}
	if p != nil && n == 0 && v.size == 0 {
		p.release(st.store)
		p = nil
	}
	st.outputMu.Lock()
	if p != nil {
		if st.interactionLease != nil {
			if v.spill == nil {
				st.text.add(v.memory[st.outputCursor:])
			}
			st.text.add(data[:n])
		}
		st.output = bytes.Buffer{}
		st.spill, st.spilled = p, v.size+n
	}
	if err != nil {
		st.captureErr = fmt.Errorf("could not keep all command output. Check temporary storage: %w", err)
	}
	st.signalOutputLocked()
	st.outputMu.Unlock()
	return len(data), nil
}
