package settingspages

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

// The settings form and category rail have separate keyboard selection and
// pointer hover. Motion on the form must not change which field receives keys.
// Field help lives in the empty row above the footer rule: the hovered
// field's description, otherwise the focused field's. It never takes body
// rows, never sits beside a control, and the footer row stays one line.
func TestFieldHelpReadsInTheRowAboveTheFooterRule(t *testing.T) {
	th := theme.DefaultDark()
	model := New(th, setting.App{Editor: setting.Editor{TabSize: 4}}, nil)
	model.SelectCategory(catEditor)
	body := NewSurface(th, model)
	host := ui.NewHost(th, body)
	body.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
	host.Resize(120, 30)
	body.form.FocusField("tab-size")
	body.FocusForm()
	host.MarkLayout()
	host.Layout()
	helpRow := body.Bounds().H - footerRows - 1
	paint := func() string {
		buf := surface.NewCellBuffer(120, 30)
		host.Paint(buf)
		return settingsRow(buf, helpRow, 120)
	}
	tabSize, wordWrap := body.form.Field("tab-size").FieldState(), body.form.Field("word-wrap").FieldState()
	if row := paint(); !strings.Contains(row, tabSize.Description[:20]) {
		t.Fatalf("focused field's help not in the row above the rule: %q", row)
	}
	formRect, _ := host.ScreenRect(WorkspaceSettingsFormID)
	wrap := body.form.Field("word-wrap").Bounds()
	host.Handle(tea.MouseMotionMsg{X: formRect.X + 2, Y: formRect.Y + wrap.Y})
	if row := paint(); !strings.Contains(row, wordWrap.Description[:20]) {
		t.Fatalf("hovered field's help did not replace the focused one: %q", row)
	}
}
