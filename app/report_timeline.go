package app

import (
	"cmp"
	"os"
	"slices"
	"strings"
	"time"
)

const reportTimelineLines = 3000

// reportTimeline puts the lines of several process logs into one order, so a
// reader sees an action of the user beside the answer of the core. A line that
// does not start with a time, such as a stack, stays out: its log has it.
type reportTimeline struct{ lines []timelineLine }

type timelineLine struct {
	at   time.Time
	text string
}

func (t *reportTimeline) add(source, path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	if cut := len(raw) - reportLogTail; cut > 0 {
		raw = raw[cut:]
	}
	for line := range strings.Lines(string(raw)) {
		stamp, rest, ok := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		if !ok {
			continue
		}
		if at, err := time.Parse(time.RFC3339, stamp); err == nil {
			t.lines = append(t.lines, timelineLine{at, stamp + " " + source + " " + rest})
		}
	}
}

func (t *reportTimeline) text() string {
	slices.SortStableFunc(t.lines, func(a, b timelineLine) int { return a.at.Compare(b.at) })
	lines := t.lines[max(0, len(t.lines)-reportTimelineLines):]
	var b strings.Builder
	for _, line := range lines {
		b.WriteString(line.text)
		b.WriteByte('\n')
	}
	return cmp.Or(b.String(), "No log lines.\n")
}
