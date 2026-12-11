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
// The shell receives the hovered or focused field's hint without reserving
// a help row in the page or changing the keyboard target.
func TestFieldHintFollowsHoverWithoutTakingFormSpace(t *testing.T) {
	th := theme.DefaultDark()
	model := New(th, setting.App{Editor: setting.Editor{TabSize: 4}}, nil)
	model.SelectCategory(catEditor)
	body := NewSurface(th, model)
	host := ui.NewHost(th, body)
	body.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
	host.Resize(120, 30)
	host.Layout()
	body.form.FocusField("tab-size")
	body.FocusForm()
	host.MarkLayout()
	host.Layout()
	paint := func() string {
		buf := surface.NewCellBuffer(120, 30)
		host.Paint(buf)
		return bufferPlain(buf)
	}
	tabSize, wordWrap := body.form.Field("tab-size").FieldState(), body.form.Field("word-wrap").FieldState()
	if got := body.FieldHint(host.Focused()); got != tabSize.Description {
		t.Fatalf("focused field did not publish its hint: %q", got)
	}
	formRect, _ := host.ScreenRect(WorkspaceSettingsFormID)
	wrap := body.form.Field("word-wrap").Bounds()
	host.Handle(tea.MouseMotionMsg{X: formRect.X + 2, Y: formRect.Y + wrap.Y})
	if got := body.FieldHint(host.Focused()); got != wordWrap.Description {
		t.Fatalf("hovered field did not publish its hint: %q", got)
	}
	if text := paint(); !body.statusRect.Empty() || strings.Contains(text, wordWrap.Description) || strings.Contains(text, tabSize.Description) {
		t.Fatalf("field guidance consumed form space:\n%s", text)
	}
	host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	host.Handle(tea.KeyPressMsg{Code: '8', Text: "8"})
	if got := model.AppSettings().Editor.TabSize; got != 8 {
		t.Fatalf("hover took typing away from Tab size: %d", got)
	}
	if got := body.FieldHint(host.Focused()); got != tabSize.Description {
		t.Fatalf("typing left the hint on a different field: %q", got)
	}
}
