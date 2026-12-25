package logger

import (
	"fmt"
	"hash/fnv"
	"strings"
	"time"
)

// A line that returns is evidence once; a thousand copies push out the lines
// that explain it. The first copies are written, then every power of two with
// the count. A line that stayed away for repeatQuiet starts again.
const (
	repeatKeep  = 4
	repeatQuiet = 10 * time.Minute
	repeatLines = 512
)

type repeat struct {
	count int
	last  time.Time
}

// repeats belongs to one writer goroutine.
type repeats map[uint64]repeat

// admit returns the line to write, or false for a copy that is only counted.
// Lines that differ only in numbers, such as an elapsed time, are copies.
// Text of several lines, such as a stack, is never a copy.
func (r repeats) admit(now time.Time, line string) (string, bool) {
	_, body, ok := strings.Cut(line, " ")
	if !ok || strings.IndexByte(line, '\n') != len(line)-1 {
		return line, true
	}
	hash := fnv.New64a()
	start := 0
	for i := range len(body) {
		digit := body[i] >= '0' && body[i] <= '9'
		if digit || body[i] == '.' && start == i && i > 0 { // 2s and 1.5s are both numbers
			_, _ = hash.Write([]byte(body[start:i]))
			start = i + 1
		}
	}
	_, _ = hash.Write([]byte(body[start:]))
	key := hash.Sum64()
	seen := r[key]
	if now.Sub(seen.last) > repeatQuiet {
		seen.count = 0
	}
	if seen.count == 0 && len(r) >= repeatLines {
		clear(r)
	}
	seen.count++
	seen.last = now
	r[key] = seen
	switch {
	case seen.count <= repeatKeep:
		return line, true
	case seen.count&(seen.count-1) == 0:
		return fmt.Sprintf("%s repeated=%d\n", line[:len(line)-1], seen.count), true
	}
	return "", false
}
