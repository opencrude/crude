package corestop

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
)

// Question is a decision that Crude needs before it can start. No is the
// default: Enter and Esc give it.
type Question struct {
	Title, Why string
	No, Yes    string
}

// Ask shows q below the command and reports whether the person chose Yes. An
// input that ends gives No.
func Ask(th *theme.Theme, q Question, options ...tea.ProgramOption) bool {
	m := newAsking(th, q)
	_, err := tea.NewProgram(m, options...).Run()
	return err == nil && m.yes && m.ended
}

type asking struct {
	tokens *ui.TokenSet
	q      Question
	width  int
	yes    bool // the marked choice
	ended  bool
}

func newAsking(th *theme.Theme, q Question) *asking {
	if th == nil {
		th = theme.DefaultDark()
	}
	return &asking{tokens: ui.NewTokenSet(th), q: q, width: widest + 1}
}

func (m *asking) Init() tea.Cmd { return nil }

func (m *asking) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
	case tea.KeyPressMsg:
		switch {
		case msg.Code == tea.KeyEsc, msg.Code == 'c' && msg.Mod.Contains(tea.ModCtrl):
			m.yes, m.ended = false, true
			return m, tea.Quit
		case msg.Code == tea.KeyEnter:
			m.ended = true
			return m, tea.Quit
		case msg.Code == tea.KeyLeft, msg.Code == tea.KeyRight, msg.Code == tea.KeyTab:
			m.yes = !m.yes
		case msg.Mod == 0 && msg.Code == 'y': // and Enter, as for the word yes
			m.yes = true
		case msg.Mod == 0 && msg.Code == 'n':
			m.yes = false
		}
	}
	return m, nil
}

func (m *asking) render() string {
	room := roomFor(m.width)
	lead := span{text: ui.WarningIcon.ForFont(m.tokens.NerdFont()), role: ui.ColorWarning}
	var rows []line
	for _, part := range rendering.WordWrap(m.q.Title, max(16, room-3)) {
		rows = append(rows, line{lead, {text: "  " + part, role: ui.ColorFg, attr: cell.AttrBold}})
		lead = plain(" ")
	}
	for _, part := range rendering.WordWrap(m.q.Why, max(16, room-3)) {
		rows = append(rows, line{quiet("   " + part)})
	}
	if m.ended {
		return paint(m.tokens, room, rows)
	}
	buttons := line{plain("   ")}
	for i, label := range []string{m.q.No, m.q.Yes} {
		button := span{text: " " + label + " ", role: ui.ColorFg, fill: ui.ColorPopupSubtleBg}
		if m.yes == (i == 1) {
			button.fill, button.attr = ui.ColorAccent, cell.AttrBold
		}
		if i > 0 {
			buttons = append(buttons, plain("  "))
		}
		buttons = append(buttons, button)
	}
	rows = append(rows, line{}, buttons, line{}, line{quiet("   ←→ Choose   Enter Confirm   Esc Cancel")})
	return paint(m.tokens, room, rows)
}

func (m *asking) View() tea.View { return tea.NewView(m.render()) }
