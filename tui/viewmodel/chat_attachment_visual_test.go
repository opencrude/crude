package viewmodel

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/sessiondb"
	"crude/types/attachment"
	"crude/types/conversation"
	"crude/types/setting"
)

// Opt-in fixture for scripts/tuishot.sh with the compiled viewmodel test binary:
// CRUDE_VISUAL_CHAT_ATTACHMENTS=1 ... -test.run=^TestChatAttachmentVisualAcceptance$
// F2 composer text, F3 posted text copy, F4 posted image,
// F5 cold SQLite historical text copy, F6 system image app, F7 file manager,
// F8 attachment settings, F9 quit. Esc closes each preview. An optional
// CRUDE_VISUAL_ATTACHMENT_IMAGE source reproduces a real detailed screenshot.
// Normal pointer clicks still enter through the actual painted App transcript.
func TestChatAttachmentVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_CHAT_ATTACHMENTS") != "1" {
		t.Skip("requires the repository terminal capture workflow")
	}
	app := newTranscriptAttachmentApp(t)
	text, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "Complete retained diagnostic\n\nPosted and historical versions open an editable copy. Edits do not change the original attachment.\n\nEXACT CONTENT TAIL"})
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 80, 40))
	for y := range 40 {
		for x := range 80 {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 3), G: uint8(y * 6), B: uint8(255 - x*2), A: 255})
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	if source := os.Getenv("CRUDE_VISUAL_ATTACHMENT_IMAGE"); source != "" {
		original, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		data.Reset()
		data.Write(original)
	}
	media, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedImage, Mime: "image/png", Data: data.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	posted := "Posted attachments: " + text.Label + " and " + media.Label
	app.appendActiveMessage(conversation.ChatMessage{InternalID: "visual-posted", Role: conversation.RoleUser, Content: posted, Attachments: attachment.Locate(posted, []attachment.Target{{ReferenceID: text.ID, Label: text.Label}, {ReferenceID: media.ID, Label: media.Label}})})
	historical, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "COLD SQLITE HISTORICAL CONTENT\n\nThis identity came from the retained input preparation, not a guessed session label."})
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range retainedAttachmentRows(t, historical, "Historical attachment: "+historical.Label) {
		app.appendActiveMessage(chatMessageFromCanonical(view))
	}
	app.composer.input.SetReferenceDraft("Composer draft: ", nil)
	app.composer.input.InsertReference(text)
	app.composer.input.InsertText(" and ")
	app.composer.input.InsertReference(media)
	app.composer.input.InsertText("\nPlain text: " + text.Label)
	model := &attachmentVisualModel{captureShell: captureShell{App: app}, t: t, text: text, image: media, historical: historical}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if tracePath := os.Getenv("CRUDE_VISUAL_GRAPHICS_TRACE"); tracePath != "" {
		if err := os.WriteFile(tracePath, []byte(model.trace.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

type attachmentVisualModel struct {
	captureShell
	t                       *testing.T
	text, image, historical sessiondb.Reference
	trace                   strings.Builder
}

func (m *attachmentVisualModel) Init() tea.Cmd { return tickCmd() }
func (m *attachmentVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	defer func() {
		if os.Getenv("CRUDE_VISUAL_GRAPHICS_TRACE") == "" {
			return
		}
		switch msg.(type) {
		case tea.MouseMsg, tea.KeyPressMsg:
			fmt.Fprintf(&m.trace, "%T %+v graphics=%+v", msg, msg, m.App.terminals.images)
			if mouse, ok := msg.(tea.MouseMsg); ok {
				pointer := mouse.Mouse()
				fmt.Fprintf(&m.trace, " pointer=%d,%d button=%d", pointer.X, pointer.Y, pointer.Button)
			}
			if win := currentAttachmentWindow(m.App); win != nil {
				x, y := win.Position()
				w, h := win.Size()
				fmt.Fprintf(&m.trace, " window=%d,%d %dx%d", x, y, w, h)
			}
			fmt.Fprintln(&m.trace)
		}
	}()
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			return m, m.App.openAttachmentIn(m.text.ID, "crude")
		case tea.KeyF3:
			return m, m.click(m.text.Label)
		case tea.KeyF4:
			return m, m.click(m.image.Label)
		case tea.KeyF5:
			return m, m.click(m.historical.Label)
		case tea.KeyF6:
			setAttachmentDestination(m.t, m.App, setting.AttachmentOpenSystem)
			return m, m.App.openAttachment(m.image.ID, false)
		case tea.KeyF7:
			setAttachmentDestination(m.t, m.App, setting.AttachmentOpenFileManager)
			return m, m.App.openAttachment(m.image.ID, false)
		case tea.KeyF8:
			setAttachmentDestination(m.t, m.App, setting.AttachmentOpenSystem)
			m.App.openApplicationSettings()
			return m, nil
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, command := m.App.Update(msg)
	return m, command
}
func (m *attachmentVisualModel) click(label string) tea.Cmd {
	x, y := attachmentTranscriptPoint(m.t, m.App, label)
	_, press := m.App.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	_, release := m.App.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	return tea.Batch(press, release)
}
