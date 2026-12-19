package tea

import (
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

const (
	terminalWidthProbeTimeout = 750 * time.Millisecond
	// CPR has no request ID. Limit outstanding replies and fence each
	// batch with a cursor position outside the range of measured widths.
	widthProbeBatch = 32
	widthProbeFence = 17 // zero-based column
)

// TerminalWidthProfileMsg reports completion of asynchronous terminal-grid
// calibration. Applications normally only need it as a redraw signal.
type TerminalWidthProfileMsg struct {
	Measured               int
	Corrections            int
	AmbiguousWidth         int
	LegacyGraphemeClusters bool
	Changed                bool
	// ClusterSum reports that the grid adds the parts of a text grapheme.
	ClusterSum bool
	// TextSizing confirms both explicit cell widths and two-row OSC 66 text.
	TextSizing bool
}

type startTerminalWidthProbeMsg struct{}

type terminalWidthProbeTimeoutMsg struct {
	generation uint64
	start      int
}

type terminalWidthProbe struct {
	generation    uint64
	row           int
	clusters      []string
	measurements  map[string]int
	next          int
	start         int
	timer         *time.Timer
	sizingReplies int
	sizing        [3]int
}

func (p *Program) handleTerminalWidthProbeMessage(msg Msg) (Msg, bool) {
	switch typed := msg.(type) {
	case startTerminalWidthProbeMsg:
		p.startTerminalWidthProbe()
		return nil, true
	case CursorPositionMsg:
		probe := p.widthProbe
		// The separate row keeps these three CPRs out of the grapheme
		// corpus. Missing, extra or width-only replies never enable scaling.
		if probe != nil && probe.hasSizingProbe() && typed.Y == probe.row-2 {
			if probe.sizingReplies < len(probe.sizing) {
				probe.sizing[probe.sizingReplies] = typed.X
			}
			probe.sizingReplies++
			return nil, true
		}
		if probe == nil || typed.Y != probe.row-1 {
			return msg, false
		}
		if typed.X == widthProbeFence {
			if probe.next != probe.end() || len(probe.measurements) != probe.next {
				return p.cancelWidthProbe(), false
			}
			if probe.next == len(probe.clusters) {
				return p.finishTerminalWidthProbe(), false
			}
			p.sendWidthProbeBatch()
			return nil, true
		}
		if probe.next >= probe.end() || typed.X < 0 || typed.X > widthProbeFence {
			return p.cancelWidthProbe(), false
		}
		probe.accept(typed)
		return nil, true
	case terminalWidthProbeTimeoutMsg:
		if p.widthProbe == nil || typed.generation != p.widthProbe.generation || typed.start != p.widthProbe.start {
			return nil, true
		}
		return p.cancelWidthProbe(), false
	case WindowSizeMsg:
		if probe := p.widthProbe; probe != nil && (typed.Height != probe.row || typed.Width <= widthProbeFence) {
			p.cancelWidthProbe()
		}
		return msg, false
	default:
		return msg, false
	}
}

func (p *terminalWidthProbe) hasSizingProbe() bool { return p.row >= 3 && p.start == 0 }

func (p *terminalWidthProbe) end() int {
	n := widthProbeBatch
	if p.hasSizingProbe() {
		n -= len(p.sizing)
	}
	return min(p.start+n, len(p.clusters))
}

func newTerminalWidthProbe(generation uint64, row int, additional []string) *terminalWidthProbe {
	corpus := append([]string{}, defaultTerminalWidthProbeCorpus...)
	corpus = append(corpus, additional...)
	seen := make(map[string]struct{}, len(corpus))
	clusters := make([]string, 0, len(corpus))
	for _, cluster := range corpus {
		if cluster == "" {
			continue
		}
		if _, ok := seen[cluster]; ok {
			continue
		}
		seen[cluster] = struct{}{}
		clusters = append(clusters, cluster)
	}
	if row < 1 || len(clusters) == 0 {
		return nil
	}
	return &terminalWidthProbe{
		generation:   generation,
		row:          row,
		clusters:     clusters,
		measurements: make(map[string]int, len(clusters)),
	}
}

func (p *terminalWidthProbe) sequence() string {
	var sequence strings.Builder
	// The renderer brackets the probe AND the restored row in one frame.
	sequence.WriteString(ansi.SaveCursor)
	sequence.WriteString(ansi.SetModeUnicodeCore)
	if p.hasSizingProbe() {
		sequence.WriteString(ansi.CursorPosition(1, p.row-1))
		sequence.WriteString(ansi.EraseEntireLine)
		sequence.WriteString(ansi.RequestCursorPositionReport)
		sequence.WriteString("\x1b]66;w=2; \a")
		sequence.WriteString(ansi.RequestCursorPositionReport)
		sequence.WriteString("\x1b]66;s=2; \a")
		sequence.WriteString(ansi.RequestCursorPositionReport)
		sequence.WriteString(ansi.EraseEntireLine)
	}
	for _, cluster := range p.clusters[p.start:p.end()] {
		sequence.WriteString(ansi.CursorPosition(1, p.row))
		sequence.WriteString(ansi.EraseEntireLine)
		sequence.WriteString(cluster)
		sequence.WriteString(ansi.RequestCursorPositionReport)
	}
	sequence.WriteString(ansi.CursorPosition(widthProbeFence+1, p.row))
	sequence.WriteString(ansi.RequestCursorPositionReport)
	sequence.WriteString(ansi.EraseEntireLine)
	sequence.WriteString(ansi.RestoreCursor)
	return sequence.String()
}

func (p *terminalWidthProbe) accept(position CursorPositionMsg) (consumed, complete bool) {
	if p == nil || p.next >= len(p.clusters) || position.Y != p.row-1 {
		return false, false
	}
	// Every cluster starts at one-based column 1. CursorPositionMsg is zero-based,
	// so X is exactly the terminal's measured width.
	if position.X >= 0 && position.X <= 16 {
		p.measurements[p.clusters[p.next]] = position.X
	}
	p.next++
	return true, p.next == len(p.clusters)
}

func (p *terminalWidthProbe) profile() (ansi.TerminalWidthProfile, bool) {
	if p == nil || len(p.measurements) != len(p.clusters) || p.measurements["x"] != 1 {
		return ansi.TerminalWidthProfile{}, false
	}
	profile := ansi.TerminalWidthProfile{Exact: make(map[string]int, len(p.measurements))}
	changed := false
	for cluster, measured := range p.measurements {
		if cluster == "x" {
			continue
		}
		guessed := ansi.GraphemeWidth.StringWidth(cluster)
		// Keep every measurement, including those matching the initial guess.
		// The class fallbacks below can change that guess when this profile is
		// installed; a measured grapheme must always take precedence over them.
		profile.Exact[cluster] = measured
		if guessed != measured {
			changed = true
		}
	}
	if width := p.measurements["·"]; width == 1 || width == 2 {
		profile.AmbiguousWidth = width
	}
	if width := p.measurements["🧑‍🌾"]; width > 2 {
		profile.LegacyGraphemeClusters = true
		changed = true
	}
	// A spacing vowel sign after its consonant. Kitty keeps the width of the
	// first code point (1); Ghostty adds the sign (2). The rule applies to
	// every script with such marks: Indic, Sinhala, Khmer, Myanmar and more.
	if !profile.LegacyGraphemeClusters && p.measurements["का"] == 2 {
		profile.ClusterSum = true
		changed = true
	}
	if width, ok := p.measurements["\u093e"]; ok && width == 0 {
		profile.LoneMarksZero = true
		changed = true
	}
	return profile, changed
}

var defaultTerminalWidthProbeCorpus = []string{
	"x",       // CPR calibration
	"·",       // East Asian ambiguous-width policy
	"○",       // East Asian ambiguous-width policy
	"☰",       // Unicode 15 -> 16 width change
	"🧑‍🌾",     // grapheme clustering vs legacy codepoint width
	"🏳️‍🌈",    // ZWJ + VS16
	"🇯🇵",      // regional indicators
	"🏻",       // standalone modifier disagreement
	"a\u0300", // combining mark
	"क्‍ष",    // complex language grapheme
	"का",      // spacing vowel sign: first code point or sum of the parts
	"\u093e",  // spacing vowel sign without a base
	"\u200b",  // disputed format-character width
}

func (p *Program) startTerminalWidthProbe() {
	// Row 1 CPRs can also be interpreted as modified F3 keys.
	if p.widthProbe != nil || p.height < 2 || p.width <= widthProbeFence {
		return
	}
	ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{})
	p.widthProbeGeneration++
	probe := newTerminalWidthProbe(p.widthProbeGeneration, p.height, p.widthProbeClusters)
	if probe == nil {
		return
	}
	p.widthProbe = probe
	p.sendWidthProbeBatch()
}

func (p *Program) sendWidthProbeBatch() {
	probe := p.widthProbe
	if probe.timer != nil {
		probe.timer.Stop()
	}
	probe.start = probe.next
	row, seq := probe.row, probe.sequence()
	p.queueRendererCommand(func(r renderer) { r.probeWidths(row, seq) })
	timeout := terminalWidthProbeTimeoutMsg{probe.generation, probe.start}
	probe.timer = time.AfterFunc(terminalWidthProbeTimeout, func() { p.Send(timeout) })
}

// Never publish a partial prefix. A lost reply can be anywhere in the
// stream, so even plausible widths could belong to different glyphs.
func (p *Program) cancelWidthProbe() TerminalWidthProfileMsg {
	if probe := p.widthProbe; probe != nil && probe.timer != nil {
		probe.timer.Stop()
	}
	p.widthProbe = nil
	return TerminalWidthProfileMsg{}
}

func (p *Program) finishTerminalWidthProbe() TerminalWidthProfileMsg {
	probe := p.widthProbe
	if probe == nil {
		return TerminalWidthProfileMsg{}
	}
	p.cancelWidthProbe()
	profile, changed := probe.profile()
	ansi.SetTerminalWidthProfile(profile)
	if changed {
		// Width changes invalidate both the old UV cells and physical terminal
		// contents. A same-size resize erases and forces one clean redraw.
		p.renderer.resize(p.width, p.height)
	}
	return TerminalWidthProfileMsg{
		Measured:               len(probe.measurements),
		Corrections:            len(profile.Exact),
		AmbiguousWidth:         profile.AmbiguousWidth,
		LegacyGraphemeClusters: profile.LegacyGraphemeClusters,
		ClusterSum:             profile.ClusterSum,
		Changed:                changed,
		TextSizing:             probe.sizingReplies == 3 && probe.sizing == [3]int{0, 2, 4} && probe.measurements["x"] == 1,
	}
}
