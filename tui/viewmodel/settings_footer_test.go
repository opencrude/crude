package viewmodel

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shellfooter"
	"crude/tui/ui"
)

func TestSettingsFieldHintUsesSharedFooter(t *testing.T) {
	const protocolHint = "Turn on if HTTP/2 fails in your network."
	for _, width := range []int{160, 80, 50} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			app, _, _ := newSettingsPromptApp(t)
			app.Update(tea.WindowSizeMsg{Width: width, Height: 24})
			page, _ := app.openSettingsPage(settingsui.PageConnection, "")
			app.View()
			page.FocusField("network-disable-http2")
			app.View()

			footerY := app.height - app.frameBottomRow() - 1
			row := shellBufferRow(app, footerY)
			if !strings.Contains(row, "Workspace") {
				t.Fatalf("compact hint and status controls did not share the footer: %q", row)
			}
			if width == 160 && !strings.Contains(row, protocolHint) {
				t.Fatalf("the full short hint did not fit: %q", row)
			}
			short := protocolHint
			if width == 50 {
				short = "F1 Help"
			}
			assertSettingsHintOnLeftRail(t, app, row, short)
			for y := app.shellTopRow(); y < footerY-1; y++ {
				if strings.Contains(shellBufferRow(app, y), protocolHint) {
					t.Fatal("the Settings page still paints its own hint")
				}
			}

			rowJourneyKey(t, app, tea.KeyTab)
			row = shellBufferRow(app, footerY)
			if strings.Contains(row, protocolHint) || width == 160 && !strings.Contains(row, "Crude checks an HTTP/2 connection") {
				t.Fatalf("Tab did not replace the field hint: %q", row)
			}
			app.openSettingsRail()
			app.View()
			if row := shellBufferRow(app, footerY); strings.Contains(row, "Crude checks an HTTP/2") {
				t.Fatalf("Settings search retained the content's hint: %q", row)
			}
		})
	}
}

func TestGeneralSettingsShowsOnlyOneBottomLeftHint(t *testing.T) {
	const hint = "Crude always asks about unsaved work."
	app, _, _ := newSettingsPromptApp(t)
	app.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	page, _ := app.openSettingsPage(settingsui.PageGeneral, "")
	app.View()
	page.FocusField("workspace-switch-confirm")
	app.View()

	footerY := app.height - app.frameBottomRow() - 1
	row := shellBufferRow(app, footerY)
	assertSettingsHintOnLeftRail(t, app, row, hint)
	if strings.Contains(row, "Tab next") || strings.Contains(row, "Ctrl+W close") {
		t.Fatalf("field guidance did not replace the generic shortcuts: %q", row)
	}
	for y := range footerY {
		if strings.Contains(shellBufferRow(app, y), hint) {
			t.Fatalf("workspace-switch hint was repeated on row %d", y)
		}
	}
	app.Update(tea.WindowSizeMsg{Width: 50, Height: 22})
	app.View()
	row = shellBufferRow(app, app.height-app.frameBottomRow()-1)
	if !strings.Contains(row, "Workspace") || !strings.Contains(row, "F1 Help") {
		t.Fatalf("a long hint hid the Workspace destination on a phone: %q", row)
	}
}

func TestAppearanceFieldHelpFitsOrOpensInFull(t *testing.T) {
	const sentence = "For Arabic, Hebrew and Persian."
	const last = "Choose Terminal only if your terminal puts this text in order itself."
	app, _, _ := newSettingsPromptApp(t)
	page, _ := app.openSettingsPage("appearance", "")
	app.View()
	page.FocusField("right-to-left")
	app.View()
	row := func() string { return shellBufferRow(app, app.height-app.frameBottomRow()-1) }
	assertSettingsHintOnLeftRail(t, app, row(), sentence)
	if strings.Contains(row(), "…") {
		t.Fatalf("desktop hint cut short: %q", row())
	}

	app.Update(tea.WindowSizeMsg{Width: 50, Height: 22})
	app.View()
	for _, click := range []bool{false, true} {
		const label = "F1 Help"
		assertSettingsHintOnLeftRail(t, app, row(), label)
		if click {
			rowJourneyClick(t, app, strings.Index(row(), label)+3, app.height-app.frameBottomRow()-1, tea.MouseLeft)
		} else {
			rowJourneyKey(t, app, tea.KeyF1)
		}
		win := app.windowManager.Focused()
		if win == nil {
			t.Fatalf("field help did not open (click=%v)", click)
		}
		frame, ok := win.Content.(*ui.WindowFrameWidget)
		if !ok {
			t.Fatalf("field help did not open a native window: %T", win.Content)
		}
		reader, ok := frame.Body().(*ui.TextReader)
		if !ok || !strings.HasPrefix(reader.TextArea().Value(), sentence) || !strings.HasSuffix(reader.TextArea().Value(), last) {
			t.Fatal("field help did not offer the entire description")
		}
		rowJourneyKey(t, app, tea.KeyEsc)
		if app.activeSettingsPage() != page || app.windowManager.Focused() != nil {
			t.Fatal("closing help did not return to Appearance")
		}
	}
	app.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	app.View()
	assertSettingsHintOnLeftRail(t, app, row(), sentence)
}

func assertSettingsHintOnLeftRail(t *testing.T, app *App, row, hint string) {
	t.Helper()
	footer, ok := app.rootHost.ScreenRect(shellfooter.ScreenID)
	if !ok {
		t.Fatal("shell footer is not mounted")
	}
	left, _ := ui.ShellContentRail(app.rootHost.Tokens(), footer.W)
	if got, want := strings.Index(row, hint), footer.X+left; got != want {
		t.Fatalf("hint starts at column %d, want left rail %d: %q", got, want, row)
	}
}

func TestSettingsValidationStaysWithTheField(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	page, _ := app.openSettingsPage("editor", "")
	app.View()
	page.FocusField("tab-size")
	_, cmd := app.Update(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.PasteMsg{Content: "99"})
	runAppCommand(t, app, cmd)
	app.View()
	if !strings.Contains(bufferPlain(settingsPaintForTest(app, page)), "Enter a number from 1 to 32.") {
		t.Fatal("invalid input did not show a correction next to its field")
	}
	footerY := app.height - app.frameBottomRow() - 1
	if row := shellBufferRow(app, footerY); strings.Contains(row, "Tab width") || strings.Contains(row, "Enter a number") {
		t.Fatalf("the footer duplicated field guidance during validation: %q", row)
	}
}
