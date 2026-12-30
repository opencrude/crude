package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
)

// A track without room for its choices is a list, and a track again when the
// form is wide enough. A list that is open elsewhere stays open.
func TestTrackWithoutRoomIsAList(t *testing.T) {
	long := SegmentedFieldState("long", "When you change the model", []FormOption{{ID: "ask", Label: "Ask first"}, {ID: "sum", Label: "Send a summary"}, {ID: "all", Label: "Send the whole chat"}}, "ask", "")
	theme := SelectFieldState("theme", "Theme", "a", []FormOption{{ID: "a", Label: "Dark"}, {ID: "b", Label: "Light"}, {ID: "c", Label: "Warm"}, {ID: "d", Label: "Midnight"}}, "")
	form, model, _ := paintedForm(t, long, theme)
	if got := model.Field("long").Type; got != FieldCycle {
		t.Fatalf("a wide form has no track: type %v", got)
	}
	form.Field("theme").Handle(EventContext{}, KeyEvent(tea.KeyPressMsg{Code: tea.KeyEnter}))
	form.Layout(LayoutContext{}, Rect{W: 44, H: 14})
	if got := model.Field("long").Type; got != FieldSelect {
		t.Fatalf("a narrow form keeps a control that does not fit: type %v", got)
	}
	if !form.Field("theme").SelectOpen() {
		t.Fatal("the change closed another list")
	}
	buf := surface.NewCellBuffer(44, 14)
	form.Paint(buf, 0, 0, PaintContext{})
	if text := formBufferPlain(buf); strings.ContainsAny(text, "‹›") || !strings.Contains(text, "Ask first") {
		t.Fatalf("the narrow form shows a stepper:\n%s", text)
	}
	form.Layout(LayoutContext{}, Rect{W: 90, H: 14})
	if !form.Field("long").hideDescription {
		t.Fatal("the new control does not have the choices of its form")
	}
	if got := model.Field("long").Type; got != FieldCycle || model.Field("long").Value.String() != "ask" {
		t.Fatalf("the track did not come back: type %v", got)
	}
}

// Check boxes that follow each other are one group.
func TestCheckBoxesAreATightGroup(t *testing.T) {
	form, _, buf := paintedForm(t, ToggleFieldState("a", "Line numbers", true, ""), ToggleFieldState("b", "Word wrap", false, ""), TextFieldState("c", "Name", "x", ""))
	form.SetFieldGap(1) // as in Settings
	form.Layout(LayoutContext{}, Rect{W: 90, H: 10})
	buf.Clear()
	form.Paint(buf, 0, 0, PaintContext{})
	row := func(text string) int {
		for y := range buf.Height() {
			if formColOf(buf, y, text) >= 0 {
				return y
			}
		}
		t.Fatalf("no %q:\n%s", text, formBufferPlain(buf))
		return -1
	}
	first, second, field := row("Line numbers"), row("Word wrap"), row("Name")
	if second != first+1 || field != second+2 {
		t.Fatalf("rows %d, %d and %d", first, second, field)
	}
	if box := formColOf(buf, first, "[x]"); box < 0 || formColOf(buf, first, "Line numbers") != box+4 {
		t.Fatalf("the label is not beside its box:\n%s", formBufferPlain(buf))
	}
}

func TestShortPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	outside := filepath.Join(filepath.VolumeName(home)+string(filepath.Separator), "elsewhere", "x")
	for path, want := range map[string]string{
		home:                               "~",
		filepath.Join(home, "work", "app"): "~" + string(filepath.Separator) + filepath.Join("work", "app"),
		home + "-old":                      home + "-old",
		outside:                            outside,
		"src/main.go":                      "src/main.go",
		"https://example.test/a/b.git":     "https://example.test/a/b.git",
		"":                                 "",
	} {
		if got := ShortPath(path); got != want {
			t.Errorf("%q is %q, want %q", path, got, want)
		}
	}
}

// The title of a window stands on the column of the text below it, and a tall
// window has a blank row between the two.
func TestTitleStandsOnTheColumnOfTheContent(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	tokens := NewTokenSet(th)
	for _, height := range []int{12, 24} {
		list := NewList("list", tokens)
		list.SetFlushRows(true)
		list.SetItems([]ListItem{{ID: "a", Label: "Alpha"}})
		query := NewSearchInput("query", tokens)
		query.SetPlaceholder("Find it")
		frame := NewWindowFrame("frame", FrameWindow, tokens)
		frame.SetTitle("Places")
		frame.SetClosable(true)
		frame.SetContent(newQueryList("body", query, list, tokens))
		host := NewHost(th, frame)
		host.Resize(60, height)
		host.Layout()
		buf := surface.NewCellBuffer(60, height)
		host.Paint(buf)
		at := func(text string) (int, int) {
			for y := range buf.Height() {
				if x := formColOf(buf, y, text); x >= 0 {
					return x, y
				}
			}
			t.Fatalf("no %q:\n%s", text, formBufferPlain(buf))
			return -1, -1
		}
		titleX, titleY := at("Places")
		fieldX, fieldY := at("Find it")
		rowX, _ := at("Alpha")
		if titleX != fieldX || rowX != fieldX {
			t.Errorf("columns at %d rows: title %d, field %d, row %d", height, titleX, fieldX, rowX)
		}
		want := 1
		if height >= 18 {
			want = 2
		}
		if titleY != 1 || fieldY != titleY+want {
			t.Errorf("rows at %d rows: title %d, field %d", height, titleY, fieldY)
		}
	}
}

func TestShareBarIsALineInHalfCells(t *testing.T) {
	for share, want := range map[float64]string{0: "", .01: "╸", .5: "━━", .6: "━━╸", 1: "━━━━"} {
		if got := strings.TrimRight(string(ShareBar(4, share)), "\x00"); got != want {
			t.Errorf("share %v is %q, want %q", share, got, want)
		}
	}
}
