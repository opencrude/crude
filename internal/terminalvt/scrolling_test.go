//go:build cgo

package terminalvt

import (
	"fmt"
	"strings"
	"testing"
)

func TestAnchoredRowsFollowIdentityThroughEvictionAndRejectResetCoordinates(t *testing.T) {
	e := newTestEngine(t, Options{Cols: 24, Rows: 4, ScrollbackLines: 32})
	for i := range 40 {
		e.Feed(fmt.Appendf(nil, "identity-%04d\r\n", i))
	}
	p, err := e.Rows(RowRequest{Start: 16})
	if err != nil {
		t.Fatal(err)
	}
	want := text(p)
	for i := 40; i < 52; i++ {
		e.Feed(fmt.Appendf(nil, "identity-%04d\r\n", i))
		q, err := e.Rows(RowRequest{Start: p.Start, HistoryEpoch: p.HistoryEpoch, HistoryBase: p.HistoryBase})
		if err != nil {
			t.Fatal(err)
		}
		if text(q) != want || q.HistoryEpoch != p.HistoryEpoch || q.HistoryBase <= p.HistoryBase || q.Start != p.Start-1 {
			t.Fatalf("anchor %d moved to wrong rows: before start=%d epoch=%d base=%d after start=%d epoch=%d base=%d before=%q after=%q", i, p.Start, p.HistoryEpoch, p.HistoryBase, q.Start, q.HistoryEpoch, q.HistoryBase, want, text(q))
		}
		p = q
	}
	// A request admitted before resize/reset may execute only afterwards. It
	// receives one whole current viewport with new identity, never a partial
	// selection page from unrelated coordinates or an unbounded retry signal.
	request := RowRequest{Start: p.Start, Count: 1, HistoryEpoch: p.HistoryEpoch, HistoryBase: p.HistoryBase}
	e.Feed([]byte("\x1bcnew-reset\r\nsecond"))
	q, err := e.Rows(request)
	if err != nil || q.HistoryEpoch == p.HistoryEpoch || len(q.Cells) != q.GridRows || !strings.Contains(text(q), "new-reset") {
		t.Fatalf("reset race page start=%d epoch=%d len=%d text=%q err=%v", q.Start, q.HistoryEpoch, len(q.Cells), text(q), err)
	}
	if err := e.Resize(16, 6); err != nil {
		t.Fatal(err)
	}
	r, err := e.Rows(request)
	if err != nil || r.HistoryEpoch == q.HistoryEpoch || len(r.Cells) != 6 || r.Cols != 16 {
		t.Fatalf("reflow race=%+v err=%v", r, err)
	}
}

func TestResizeScrollbackPolicySurvivesReset(t *testing.T) {
	for _, tc := range []struct {
		name         string
		keepsHistory bool
		wantTop      string
		wantHistory  int
	}{
		{"normal reflow", false, "first", 0},
		{"pty redraws live grid", true, "fourth", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEngine(t, Options{Cols: 20, Rows: 4, ResizeKeepsScrollback: tc.keepsHistory})
			e.Feed([]byte("pre-reset\x1bcfirst\r\n\r\nthird\r\nfourth\r\nfifth\r\nsixth\r\nprompt> "))
			if err := e.Resize(20, 9); err != nil {
				t.Fatal(err)
			}
			live, err := e.Rows(RowRequest{Start: -1})
			if err != nil {
				t.Fatal(err)
			}
			lines := live.Lines()
			if live.Start != tc.wantHistory || lines[0] != tc.wantTop || lines[live.Cursor.Y] != "prompt>" {
				t.Fatalf("live after growth: start=%d, cursor=%+v, rows=%q", live.Start, live.Cursor, lines)
			}
			// Blank lines written by the child are real output. Preserve this
			// separator, even when the first rows stay outside the active grid.
			top, err := e.Rows(RowRequest{Start: 0})
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(top.Lines()[:3], "\n"); got != "first\n\nthird" {
				t.Fatalf("oldest rows = %q", got)
			}
		})
	}
}

func TestResizeAfterPublishingDoesNotTurnPaddingIntoHistory(t *testing.T) {
	e := newTestEngine(t, Options{Cols: 20, Rows: 16})
	if _, err := e.StreamRows(RowRequest{Start: -1}); err != nil {
		t.Fatal(err)
	}
	if err := e.Resize(20, 7); err != nil {
		t.Fatal(err)
	}
	e.Feed([]byte("first output\r\nprompt> "))
	top, err := e.Rows(RowRequest{Start: 0})
	if err != nil {
		t.Fatal(err)
	}
	if top.Total != 7 || top.Lines()[0] != "first output" || top.Lines()[1] != "prompt>" {
		t.Fatalf("initial padding became scrollback after resize: total=%d rows=%q", top.Total, top.Lines())
	}
}

func TestGrowingAndNarrowingKeepsTheRevealedRows(t *testing.T) {
	e := newTestEngine(t, Options{Cols: 10, Rows: 2})
	e.Feed([]byte("1A\r\n2B\r\n3C\r\n"))
	if err := e.Resize(8, 4); err != nil {
		t.Fatal(err)
	}
	p, err := e.Rows(RowRequest{Start: -1})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.Lines(), "\n"); got != "1A\n2B\n3C\n" || p.Start != 0 || p.Cursor.Y != 3 {
		t.Fatalf("simultaneous rows/columns resize: start=%d, cursor=%+v, rows=%q", p.Start, p.Cursor, got)
	}
}
