package corestop

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"crude/core/coreprotocol"
	"crude/tui/cell"
	"crude/tui/compositor"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/usertext"
)

// widest keeps the lines short enough to read in a wide terminal.
const widest = 76

type span struct {
	text string
	role ui.SemanticColor
	attr cell.Attrs
	fill ui.SemanticColor // the surface of a button; 0 for the terminal's own
}

type line []span

func (l line) text() string {
	var b strings.Builder
	for _, s := range l {
		b.WriteString(s.text)
	}
	return strings.TrimRight(b.String(), " ")
}

func plain(text string) span  { return span{text: text, role: ui.ColorFg} }
func quiet(text string) span  { return span{text: text, role: ui.ColorMuted} }
func strong(text string) span { return span{text: text, role: ui.ColorFg, attr: cell.AttrBold} }

// marks are the signs before a row: what the product shows for the same state.
type marks struct {
	busy, idle span
	stopped    bool // the work is saved
}

// Report says what the core does now, for a pipe and for --core-status.
func Report(status coreprotocol.CoreStatus, now time.Time) string {
	rows := append([]line{heading(status, now)}, inventory(status, marks{busy: plain("*"), idle: quiet("-")})...)
	rows = append(rows, line{})
	if status.WindowDetail != "" {
		rows = append(rows, line{plain(oneLine(status.WindowDetail))})
	}
	if status.Server {
		rows = append(rows, line{plain("It keeps running without a window.")})
	}
	rows = append(rows, line{quiet(fmt.Sprintf("Process %d, %s", status.PID, status.Executable))})
	var b strings.Builder
	for _, row := range rows {
		b.WriteString(row.text())
		b.WriteByte('\n')
	}
	return b.String()
}

func heading(status coreprotocol.CoreStatus, now time.Time) line {
	head := line{{text: "Crude", role: ui.ColorAccent, attr: cell.AttrBold}}
	if status.StartedAt.IsZero() {
		return head
	}
	return append(head, quiet("  running for "+age(now.Sub(status.StartedAt))))
}

func age(d time.Duration) string {
	count := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch {
	case d < 2*time.Minute:
		return "a minute"
	case d < time.Hour:
		return count(int(d.Minutes()), "minute")
	case d < 48*time.Hour:
		return count(int(d.Hours()), "hour")
	}
	return count(int(d.Hours()/24), "day")
}

// inventory lists each folder that has something in it: the agents at work with
// what they do, the programs in terminals, and the agents at rest on one row.
func inventory(status coreprotocol.CoreStatus, mark marks) []line {
	var rows []line
	for _, w := range status.Workspaces {
		var body []line
		width := 0
		for _, chat := range w.Chats {
			if chat.Work != "" {
				width = max(width, rendering.VisibleWidth(chat.Name))
			}
		}
		var resting []string
		for _, chat := range w.Chats {
			if chat.Work == "" {
				resting = append(resting, chat.Name)
				continue
			}
			doing := chat.Work
			if mark.stopped {
				doing = "Stopped. Open the chat to go on."
			}
			pad := strings.Repeat(" ", width-rendering.VisibleWidth(chat.Name)+2)
			body = append(body, line{plain("  "), mark.busy, plain(" "), strong(chat.Name), quiet(pad + doing)})
		}
		for _, work := range w.TerminalWork {
			body = append(body, line{plain("  "), mark.busy, plain(" "), plain(usertext.Sentence(oneLine(work)))})
		}
		switch {
		case w.ObservationError != "":
			body = append(body, line{plain("  "), mark.busy, plain(" "), plain("This folder does not answer.")})
		case w.Operations > 0 && len(body) == 0:
			body = append(body, line{plain("  "), mark.busy, plain(" "), plain("Crude finishes some work here.")})
		}
		if len(resting) > 0 {
			state := "  Ready"
			if mark.stopped {
				state = "  Saved"
			}
			body = append(body, line{plain("  "), mark.idle, plain(" "), plain(names(resting)), quiet(state)})
		}
		if len(body) > 0 {
			rows = append(rows, line{}, line{quiet(shortPath(w.Root))})
			rows = append(rows, body...)
		}
	}
	return rows
}

// busyNames are the agents at work, by name.
func busyNames(status coreprotocol.CoreStatus) []string {
	var out []string
	for _, w := range status.Workspaces {
		for _, chat := range w.Chats {
			if chat.Work != "" {
				out = append(out, chat.Name)
			}
		}
	}
	return out
}

func programs(status coreprotocol.CoreStatus) (n int) {
	for _, w := range status.Workspaces {
		n += len(w.TerminalWork)
	}
	return n
}

// names joins names as people do, and counts those that do not help.
func names(all []string) string {
	const shown = 4
	switch n := len(all); {
	case n == 0:
		return ""
	case n == 1:
		return all[0]
	case n > shown:
		return strings.Join(all[:shown-1], ", ") + fmt.Sprintf(" and %d more", n-shown+1)
	default:
		return strings.Join(all[:n-1], ", ") + " and " + all[n-1]
	}
}

// consequence says what a stop does to the work that runs, one thing a line.
func consequence(status coreprotocol.CoreStatus) []string {
	var parts []string
	switch busy := busyNames(status); {
	case len(busy) == 1:
		parts = append(parts, busy[0]+" is at work. After a stop it can go on from the same place.")
	case len(busy) > 1:
		parts = append(parts, names(busy)+" are at work. After a stop they can go on from the same place.")
	}
	switch n := programs(status); {
	case n == 1:
		parts = append(parts, "A stop ends the program in the terminal.")
	case n > 1:
		parts = append(parts, fmt.Sprintf("A stop ends %d programs in terminals.", n))
	}
	switch {
	case status.Clients == 1:
		parts = append(parts, "A stop closes the open Crude window.")
	case status.Clients > 1:
		parts = append(parts, fmt.Sprintf("A stop closes %d open Crude windows.", status.Clients))
	}
	if len(parts) == 0 {
		parts = append(parts, "Crude finishes some work. A stop interrupts it.")
	}
	return parts
}

func (m *model) lines() []line {
	dot := ui.ActivityDot(m.frame)
	working, rest := span{text: dot, role: ui.ColorAccent}, quiet("○")
	saved := span{text: ui.SuccessIcon.ForFont(m.tokens.NerdFont()), role: ui.ColorSuccess}
	mark := marks{busy: working, idle: rest}
	if m.phase == phaseDone {
		mark = marks{busy: span{text: "!", role: ui.ColorWarning}, idle: saved, stopped: true}
	}
	var rows []line
	if m.known {
		rows = append(rows, heading(m.status, m.now()))
		rows = append(rows, inventory(m.status, mark)...)
		rows = append(rows, line{})
	}
	wrapped := func(lead span, text string) {
		for i, part := range rendering.WordWrap(text, max(16, m.room()-2)) {
			if i > 0 {
				lead = plain(" ")
			}
			rows = append(rows, line{lead, plain(" " + part)})
		}
	}
	switch m.phase {
	case phaseRead:
		if !m.known {
			rows = append(rows, line{working, quiet(" Looking at what runs…")})
		}
	case phaseAsk:
		for _, text := range consequence(m.status) {
			for _, part := range rendering.WordWrap(text, m.room()) {
				rows = append(rows, line{plain(part)})
			}
		}
		if m.reason != "" {
			for _, part := range rendering.WordWrap(m.reason, m.room()) {
				rows = append(rows, line{quiet(part)})
			}
		}
		rows = append(append(rows, line{}), m.buttons()...)
	case phaseWait:
		who := names(busyNames(m.status))
		if who == "" {
			who = "the work"
		}
		is := " is"
		if len(busyNames(m.status)) > 1 {
			is = " are"
		}
		wrapped(working, "Crude stops when "+who+is+" done.")
		rows = append(append(rows, line{}), m.buttons()...)
	case phaseStop:
		rows = append(rows, line{working, plain(" Stopping Crude…")})
		note := "It saves your work and stops the commands that still run."
		if m.slow() {
			note = "This takes longer than usual. You can close the terminal: the stop goes on."
		}
		rows = append(rows, notes(note, m.room())...)
	case phaseDone:
		text := "Crude stopped. Run crude to open it again."
		if len(busyNames(m.status)) == 0 && m.known {
			text = "Crude stopped. Everything is saved. Run crude to open it again."
		}
		wrapped(saved, text)
	case phaseKept:
		rows = append(rows, line{quiet("Crude keeps running.")})
	case phaseFailed:
		wrapped(span{text: "×", role: ui.ColorError}, m.failure())
	}
	return rows
}

// buttons puts the choices on one row, or below each other without room.
func (m *model) buttons() []line {
	row, stack := line{}, []line{}
	for i, choice := range m.choices() {
		if i > 0 {
			row = append(row, plain("  "))
		}
		button := span{text: " " + choice.label + " ", role: ui.ColorFg, fill: ui.ColorPopupSubtleBg}
		if i == m.choice {
			button.fill, button.attr = ui.ColorAccent, cell.AttrBold
		}
		row, stack = append(row, button), append(stack, line{button})
	}
	if rendering.VisibleWidth(row.text()) >= m.room() {
		return stack
	}
	return []line{row}
}

// notes puts a quiet explanation under a state, whole on any width.
func notes(text string, room int) (rows []line) {
	for _, part := range rendering.WordWrap(text, max(16, room-2)) {
		rows = append(rows, line{quiet("  " + part)})
	}
	return rows
}

func roomFor(width int) int { return max(20, min(widest, width-1)) }

func (m *model) room() int { return roomFor(m.width) }

func (m *model) render() string { return paint(m.tokens, m.room(), m.lines()) }

// paint draws the lines with the colors of the person's theme on the
// terminal's own background.
func paint(tokens *ui.TokenSet, room int, rows []line) string {
	buf := surface.NewCellBuffer(room, len(rows)+1)
	for y, row := range rows {
		x := 0
		for _, s := range row {
			fg, bg := tokens.Color(s.role), cell.NoColor
			if s.fill != 0 {
				bg = tokens.Color(s.fill)
				fg = cell.ContrastInk(bg)
			}
			x = buf.WriteString(x, y, rendering.TruncateVisual(s.text, max(0, room-x), "…"), fg, bg, s.attr)
		}
	}
	return compositor.GenerateANSI(buf)
}

func shortPath(path string) string {
	home, err := os.UserHomeDir() //nolint:forbidigo // a path for a person to read, not a Crude path
	if err != nil || home == "" {
		return path
	}
	if path == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
		return "~" + string(filepath.Separator) + rest
	}
	return path
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }
