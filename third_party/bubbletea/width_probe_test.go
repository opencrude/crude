package tea

import (
	"bytes"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

func TestTerminalWidthProbeBuildsMeasuredProfile(t *testing.T) {
	ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{})
	t.Cleanup(func() { ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{}) })
	probe := &terminalWidthProbe{
		row:          20,
		clusters:     []string{"x", "·", "○", "☰", "🧑‍🌾"},
		measurements: make(map[string]int),
	}
	for index, width := range []int{1, 2, 2, 1, 4} {
		consumed, complete := probe.accept(CursorPositionMsg{X: width, Y: 19})
		if !consumed || complete != (index == 4) {
			t.Fatalf("response %d: consumed=%v complete=%v", index, consumed, complete)
		}
	}
	profile, changed := probe.profile()
	if !changed || profile.AmbiguousWidth != 2 || !profile.LegacyGraphemeClusters {
		t.Fatalf("profile = %#v changed=%v", profile, changed)
	}
	if profile.Exact["☰"] != 1 || profile.Exact["🧑‍🌾"] != 4 {
		t.Fatalf("exact corrections = %#v", profile.Exact)
	}
}

func TestTerminalWidthProbePreservesMeasurementsAfterClassFallback(t *testing.T) {
	// These independent CPR values come from Alacritty 0.13.2 directly and
	// through tmux 3.4. Some match the startup guess but not the class fallback
	// enabled by the same probe: those measurements must remain authoritative.
	for _, tc := range []struct {
		name     string
		clusters []string
		widths   []int
	}{
		{"legacy", []string{"x", "·", "🧑‍🌾", "क्‍ष", "🏴\U000e0067\U000e0062\U000e0065\U000e006e\U000e0067\U000e007f"}, []int{1, 1, 4, 2, 2}},
		{"tmux", []string{"x", "·", "🧑‍🌾", "▶️", "™️", "♥️"}, []int{1, 1, 2, 2, 2, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{})
			t.Cleanup(func() { ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{}) })
			probe := &terminalWidthProbe{row: 20, clusters: tc.clusters, measurements: make(map[string]int)}
			for _, width := range tc.widths {
				probe.accept(CursorPositionMsg{X: width, Y: 19})
			}
			profile, _ := probe.profile()
			ansi.SetTerminalWidthProfile(profile)
			for i, cluster := range tc.clusters {
				if got := ansi.GraphemeWidth.StringWidth(cluster); got != tc.widths[i] {
					t.Errorf("calibrated width of %q = %d, CPR measured %d", cluster, got, tc.widths[i])
				}
				// Exercise the rendered row as well as the width helper: padding
				// must leave the sentinel at the measured terminal column.
				buf := uv.NewScreenBuffer(20, 1)
				buf.Method = ansi.GraphemeWidth
				uv.NewStyledString(cluster+" | sentinel").Draw(buf, uv.Rect(0, 0, 20, 1))
				if got := buf.CellAt(tc.widths[i]+1, 0); got == nil || got.Content != "|" {
					t.Errorf("%q shifted rendered sentinel from CPR column %d: %#v", cluster, tc.widths[i]+1, got)
				}
			}
		})
	}
}

func TestTerminalWidthProbeSequenceIsInvisibleAndComplete(t *testing.T) {
	probe := newTerminalWidthProbe(1, 24, []string{"◆", "◆"})
	var wire bytes.Buffer
	r := newCursedRenderer(&wire, []string{"TERM=xterm-ghostty"}, 80, 24)
	v := NewView("keep the first row" + strings.Repeat("\n", 23) + "footer")
	v.AltScreen = true
	r.render(v)
	if err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	wire.Reset()
	r.probeWidths(probe.row, probe.sequence())
	if err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	sequence := wire.String()
	if strings.Contains(sequence, "keep the first row") || !strings.Contains(sequence, "footer") || strings.Index(sequence, "footer") < strings.Index(sequence, ansi.RestoreCursor) || strings.Index(sequence, "footer") > strings.Index(sequence, ansi.ResetModeSynchronizedOutput) {
		t.Fatalf("probe did not restore just the footer inside the synchronized update: %q", sequence)
	}
	if got := strings.Count(sequence, ansi.RequestCursorPositionReport); got != len(probe.clusters)+4 {
		t.Fatalf("cursor reports = %d, want sizing, one per cluster and a final marker", got)
	}
	for _, required := range []string{
		ansi.SetModeSynchronizedOutput,
		ansi.SaveCursor,
		ansi.SetModeUnicodeCore,
		ansi.EraseEntireLine,
		ansi.RestoreCursor,
		ansi.ResetModeSynchronizedOutput,
	} {
		if !strings.Contains(sequence, required) {
			t.Fatalf("probe sequence missing %q", required)
		}
	}
}

func TestTerminalWidthProbeRejectsUnrelatedCursorReport(t *testing.T) {
	probe := newTerminalWidthProbe(1, 24, nil)
	consumed, complete := probe.accept(CursorPositionMsg{X: 1, Y: 3})
	if consumed || complete || probe.next != 0 {
		t.Fatalf("unrelated report consumed=%v complete=%v next=%d", consumed, complete, probe.next)
	}
}

func TestTerminalWidthProbeLostRepliesCannotShiftChrome(t *testing.T) {
	// A gap in the middle, not a truncated tail: the two-cell reply for
	// an emoji arrives where the one-cell disclosure triangle was expected.
	ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{})
	t.Cleanup(func() { ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{}) })
	probe := &terminalWidthProbe{row: 38, clusters: []string{"x", "▾", "✅"}, measurements: make(map[string]int)}
	for _, width := range []int{1, 2} {
		probe.accept(CursorPositionMsg{X: width, Y: 37})
	}
	p := &Program{widthProbe: probe, renderer: nilRenderer{}}
	p.handleTerminalWidthProbeMessage(terminalWidthProbeTimeoutMsg{})
	if got := ansi.GraphemeWidth.StringWidth("● Updated plan <0.1s ▾"); got != 22 {
		t.Fatalf("short row occupies %d cells, want 22; the old last letter will survive the erase", got)
	}
}

func TestTerminalWidthProbeBatches(t *testing.T) {
	for _, fault := range []string{"none", "loss", "extra", "resize", "timeout"} {
		t.Run(fault, func(t *testing.T) {
			defer ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{})
			var corpus []string
			for i := range 216 {
				corpus = append(corpus, string(rune(0x4e00+i)))
			}
			p := NewProgram(nil, WithWidthProbe(corpus...))
			defer p.cancel()
			defer p.cancelWidthProbe()
			p.renderer, p.width, p.height = nilRenderer{}, 171, 38
			p.startTerminalWidthProbe()
			probe := p.widthProbe
			var result Msg
			for batch := 0; p.widthProbe != nil; batch++ {
				if batch > 10 || len(p.rendererCommands) != 1 {
					t.Fatalf("batch %d: queued %d", batch, len(p.rendererCommands))
				}
				p.flushRendererCommands()
				count := strings.Count(probe.sequence(), ansi.RequestCursorPositionReport) - 1
				if probe.hasSizingProbe() {
					for _, x := range []int{0, 2, 4} {
						p.handleTerminalWidthProbeMessage(CursorPositionMsg{Y: 36, X: x})
					}
					count -= 3
				}
				if count <= 0 || count > 32 {
					t.Fatalf("unbounded batch: %d", count)
				}
				if batch == 1 {
					p.handleTerminalWidthProbeMessage(terminalWidthProbeTimeoutMsg{generation: probe.generation})
					if p.widthProbe == nil {
						t.Fatal("stale timeout retired next batch")
					}
					switch fault {
					case "loss":
						count--
					case "extra":
						count++
					case "resize":
						p.handleTerminalWidthProbeMessage(WindowSizeMsg{Width: 80, Height: 24})
					case "timeout":
						p.handleTerminalWidthProbeMessage(terminalWidthProbeTimeoutMsg{generation: probe.generation, start: probe.start})
					}
				}
				for i := 0; i < count && p.widthProbe != nil; i++ {
					if len(p.rendererCommands) != 0 {
						t.Fatal("sent next batch without marker")
					}
					p.handleTerminalWidthProbeMessage(CursorPositionMsg{Y: 37, X: 1})
				}
				if p.widthProbe != nil {
					result, _ = p.handleTerminalWidthProbeMessage(CursorPositionMsg{Y: 37, X: widthProbeFence})
				}
			}
			if fault == "none" {
				if m, ok := result.(TerminalWidthProfileMsg); !ok || !m.TextSizing || m.Measured != len(probe.clusters) || ansi.GraphemeWidth.StringWidth(corpus[215]) != 1 {
					t.Fatalf("incomplete calibration: %+v", result)
				}
			} else if ansi.GraphemeWidth.StringWidth(corpus[0]) != 2 || len(p.rendererCommands) != 0 {
				t.Fatal("continued or published an invalid calibration")
			}
		})
	}
}
