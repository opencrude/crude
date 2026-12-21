package uv

import (
	"strings"
	"testing"
)

func TestDropFramesAcrossReads(t *testing.T) {
	raw := "\x1b]72;t=r:x=1:y=2;" + strings.Repeat("YWJj", 1024) + "\x1b\\"
	for _, split := range []int{1, 2, 4, 9, 4096, len(raw) - 2, len(raw) - 1} {
		reader := newEventScanner()
		n, events := reader.scanEvents([]byte(raw[:split]), false)
		if n != 0 || len(events) != 0 {
			t.Fatalf("split %d consumed %d bytes: %T", split, n, events)
		}
		n, events = reader.scanEvents([]byte(raw+"z"), false)
		if n != len(raw)+1 || len(events) != 2 || events[0] != UnknownOscEvent(raw) || events[1].(KeyPressEvent).Text != "z" {
			t.Fatalf("split %d leaked data or swallowed the next key", split)
		}
	}
}
