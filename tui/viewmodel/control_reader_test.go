package viewmodel

import (
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"crude/agent/provider"
	"crude/core/shellport"
	"crude/internal/providersim"
	"crude/internal/testpdf"
	"crude/tui/filetree"
	"crude/tui/imagepreview"
	"crude/types/control"
)

// The complete path of "solve the exercise that I am reading": the model asks
// what is on screen, gets the page as a picture that it can see, writes a
// typeset answer on it and looks again. The user keeps one Undo and the file.
func TestConnectedAgentAnswersOnThePDFTheUserReads(t *testing.T) {
	// Compile the drawing engines before the timed control exchange. A
	// race-instrumented first compile alone can outlast the command pump.
	// The page, its pictures and the answer are still created by the journey.
	if err := imagepreview.WarmTypst(t.Context()); err != nil {
		t.Fatal(err)
	}
	initTestSVGRenderer(t)
	provider.SetModelCap("test-model", true, true)
	var inspected atomic.Pointer[readerInspection]
	var checked atomic.Bool
	results := make(chan string, 16)
	server := providersim.New(t)
	control := func(id, command string, arguments any, extra string) providersim.ToolCall {
		raw, _ := json.Marshal(arguments)
		return providersim.ToolCall{ID: id, Name: "crude_control", Arguments: fmt.Sprintf(`{"command":%q,"arguments":%s%s}`, command, raw, extra)}
	}
	server.Respond(func(request providersim.Request) providersim.Turn {
		n := request.Index
		last := request.Messages[len(request.Messages)-1]
		for i := len(request.Messages) - 1; i >= 0 && last.Role != "tool"; i-- {
			last = request.Messages[i]
		}
		if n > 1 {
			results <- simulatedText(last.Parts)
		}
		switch n {
		case 1:
			return simulatedCalls(control("see", "reader.inspect", struct{}{}, ""))
		case 2:
			var got struct {
				Output readerInspection `json:"output"`
			}
			if err := json.Unmarshal([]byte(simulatedText(last.Parts)), &got); err != nil {
				return simulatedAnswer("bad inspection: " + err.Error())
			}
			inspected.Store(&got.Output)
			return simulatedCalls(control("look", "reader.picture", map[string]any{"page": 1, "grid": true}, ""))
		case 3:
			state := inspected.Load()
			return simulatedCalls(control("write", "reader.annotate", map[string]any{"edits": []map[string]any{
				{"action": "add", "kind": "highlight", "page": 1, "quote": "Solve x^2 = 9"},
				{"action": "add", "kind": "drawing", "page": 1, "x": 60, "y": 300, "text": "Answer", "typst": "$ x = plus.minus 3 $"},
			}}, fmt.Sprintf(`,"preconditions":{"revision":%d,"open_epoch":%d}`, state.Revision, state.OpenEpoch)))
		case 4:
			return simulatedCalls(control("check", "reader.picture", map[string]any{"page": 1, "area": []int{40, 280, 300, 360}}, ""))
		case 5:
			checked.Store(true)
		}
		return simulatedAnswer("x is 3 or -3.")
	})
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	root := t.TempDir()
	path := filepath.Join(root, "exam.pdf")
	source := testpdf.Document{Pages: []testpdf.Page{testpdf.Lines(612, 792, "Exercise 1", "Solve x^2 = 9"), testpdf.Lines(612, 792, "Exercise 2")}}.Bytes()
	if err := os.WriteFile(path, source, 0o600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, runtime, root)
	app, shells := shell.app, []remoteJourneyShell{shell}
	id := remoteJourneyCreate(t, shell)
	app.ws.SetYoloForAgent(id, true)
	remoteJourneyUntil(t, shells, func() bool { return app.ws.YoloForAgent(id) })
	app.ws.(shellport.ShellControl).StartShellControl()
	_, command := app.Update(filetree.FileSelectedMsg{Path: path})
	runAppCommand(t, app, command)
	remoteJourneyUntilWithin(t, shells, time.Minute, func() bool {
		app.View()
		view := app.activePDFView()
		return view != nil && view.State().State == "ready"
	})
	view := app.activePDFView()
	runAppCommand(t, app, app.submitInput(id, "Solve this exercise.", nil))
	remoteJourneyUntilWithin(t, shells, 90*time.Second, checked.Load)
	state := inspected.Load()
	if state == nil || state.PDF == nil || state.PDF.Page != 1 || state.PDF.Pages != 2 || !strings.HasSuffix(state.Path, "exam.pdf") || !state.Shown {
		t.Fatalf("the agent does not know what the user reads: %+v %s", state, <-results)
	}
	// Read immutable journal entries, not a counter advanced before the
	// provider goroutine finished counting pictures in the last request.
	var images [6]int
	for _, request := range server.Requests()[:5] {
		images[request.Index] = strings.Count(string(request.Raw), "data:image/png")
	}
	if images[2] != 0 || images[3] != 1 || images[4] != 2 || images[5] != 3 { // the page, the answer, the check
		for len(results) > 0 {
			t.Log(<-results)
		}
		t.Fatalf("pictures that reached the model per request: %v", images)
	}
	notes, _ := view.ListNotes(1, 0, 10)
	if len(notes) != 2 || notes[0].Kind != "highlight" || !strings.Contains(notes[1].Typst, "plus.minus 3") || notes[1].Author == "" {
		t.Fatalf("notes on the page: %+v", notes)
	}
	if screen := ansi.Strip(app.View().RenderContent()); !strings.Contains(screen, "made 2 changes") {
		t.Fatalf("the user is not told who changed the page:\n%s", screen)
	}
	// The same session identity reaches the other commands without an owner.
	if got := productRequest(t, app, "notebook.list", "", app.ws.SessionForAgent(id).SessionID, struct{}{}, nil); got.Fault != nil {
		t.Fatalf("an agent cannot list notebooks: %+v", got.Fault)
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(source) {
		t.Fatal("the PDF file changed")
	}
}

func TestReaderControlRefusesOldAndWrongDocuments(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "")
	root := t.TempDir()
	path := writePDFFixture(t, root, "book.pdf", 6)
	lines := make([]string, 200)
	for i := range lines {
		lines[i] = fmt.Sprintf("Line %d", i+1)
	}
	lines[49], lines[79] = "$$\\frac{a}{b}$$", "$$\\notacommand{$$"
	text := filepath.Join(root, "notes.md")
	if err := os.WriteFile(text, []byte(strings.Join(lines, "\n\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	shell := newRemoteJourneyShell(t, runtime, root)
	app, shells := shell.app, []remoteJourneyShell{shell}
	if got := productRequest(t, app, "reader.inspect", "", "", struct{}{}, nil); got.State != control.Applied {
		t.Fatalf("inspecting an empty window failed: %+v", got.Fault)
	}
	open := func(path string) {
		_, command := app.Update(filetree.FileSelectedMsg{Path: path})
		runAppCommand(t, app, command)
		app.View()
	}
	open(path)
	remoteJourneyUntilWithin(t, shells, time.Minute, func() bool {
		app.View()
		view := app.activePDFView()
		return view != nil && view.State().State == "ready"
	})
	view := app.activePDFView()
	inspect := func(input any) (out readerInspection) {
		t.Helper()
		got := productRequest(t, app, "reader.inspect", "", "", input, func(r *control.Request) { r.Preconditions = control.Preconditions{} })
		if got.Fault != nil || json.Unmarshal(got.Output, &out) != nil {
			t.Fatalf("inspect: %+v %s", got.Fault, got.Output)
		}
		return out
	}
	call := func(command string, at readerInspection, input any) control.Result {
		t.Helper()
		return productRequest(t, app, command, "", "", input, func(r *control.Request) {
			r.Preconditions = control.Preconditions{Revision: &at.Revision, OpenEpoch: &at.OpenEpoch}
		})
	}
	pdf := inspect(struct{}{})
	mark := map[string]any{"tab_id": pdf.Tab, "edits": []map[string]any{{"action": "add", "kind": "bookmark", "page": 2}}}
	if got := call("reader.annotate", pdf, mark); got.State != control.Applied {
		t.Fatalf("annotate: %+v", got.Fault)
	}
	if got := call("reader.annotate", pdf, mark); got.Fault == nil || got.Fault.Code != control.Stale {
		t.Fatalf("an old inspection could still write: %+v", got)
	}
	pdf = inspect(struct{}{})

	open(text)
	remoteJourneyUntil(t, shells, func() bool { return inspect(struct{}{}).Kind == "markdown" })
	note := inspect(struct{}{})
	if note.Text == nil || note.Text.Lines != 399 || note.Text.Visible[0] != 1 || note.Text.Visible[1] < 5 || note.Text.Visible[1] > 100 || len(note.Tabs) != 2 {
		t.Fatalf("text state %+v", note.Text)
	}
	if got := call("reader.annotate", note, map[string]any{"tab_id": note.Tab, "edits": mark["edits"]}); got.Fault == nil {
		t.Fatal("a text file took a PDF annotation")
	}
	if got := call("reader.annotate", note, mark); got.Fault == nil || got.Fault.Code != control.Stale {
		t.Fatal("the fence of one document opened another")
	}
	if got := call("reader.go", note, map[string]any{"line": 201}); got.State != control.Applied {
		t.Fatalf("go to line: %+v", got.Fault)
	}
	app.View()
	if at := inspect(struct{}{}).Text; at.Visible[0] > 201 || at.Visible[1] < 201 || at.Caret != 1 {
		t.Fatalf("line 201 is not on screen, or the caret moved: %+v", at)
	}

	// The PDF is behind the text now. Showing a page brings its tab back.
	if got := call("reader.go", pdf, map[string]any{"tab_id": pdf.Tab, "page": 5}); got.State != control.Applied {
		t.Fatalf("go to page: %+v", got.Fault)
	}
	app.View()
	if app.activePDFView() != view || view.State().Page != 5 {
		t.Fatalf("page 5 is not shown: %+v", view.State())
	}
	if got := call("reader.picture", pdf, map[string]any{"tab_id": pdf.Tab, "page": 1}); got.Fault == nil || len(got.Attachments) != 0 {
		t.Fatal("a caller without a session got a picture")
	}
}

// An agent checks its formulas the way the reader draws them. One mistake is
// named with its line and does not hide the parts that are correct.
func TestReaderPicturesShowHowTextDocumentsDraw(t *testing.T) {
	p := readerPainter{}
	ink := func(pic image.Image) (dark int) {
		b := pic.Bounds()
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				if r, _, _, a := pic.At(x, y).RGBA(); a != 0xffff {
					t.Fatalf("a model would see a transparent picture at %d,%d", x, y)
				} else if r < 0x6000 {
					dark++
				}
			}
		}
		return dark
	}
	text := "# Notes\n\nInline $a^2$ here.\n\n$$\n\\frac{a}{b}\n$$\n\n$$\\frac{a}{$$\n"
	pic, parts, cut, err := p.markdown(t.Context(), text, 1, 99)
	if err != nil || cut || len(parts) != 3 || parts[0].Line != 3 || parts[1].Line != 5 || parts[2].Line != 9 {
		t.Fatalf("parts %+v cut %v: %v", parts, cut, err)
	}
	if parts[0].Error+parts[1].Error != "" || parts[2].Error == "" || ink(pic) == 0 {
		t.Fatalf("wrong part has the error: %+v", parts)
	}
	if _, parts, _, err = p.markdown(t.Context(), text, 5, 6); err != nil || len(parts) != 1 {
		t.Fatalf("lines 5-6: %+v %v", parts, err)
	}
	if _, _, _, err = p.markdown(t.Context(), text, 1, 1); err == nil {
		t.Fatal("a heading was drawn as a formula")
	}

	doc := "#set text(fill: rgb(\"#000\"))\n#let twice(x) = $ 2 #x $\n\n= Title\n\n#twice($y$)\n"
	pics, cut, err := p.typst(t.Context(), doc, 6, 6)
	if err != nil || cut || len(pics) != 1 || ink(pics[0]) == 0 {
		t.Fatalf("a line that needs the rules above it: %d pictures, %v", len(pics), err)
	}
	if _, _, err := p.typst(t.Context(), doc+"#nothere\n", 7, 7); err == nil || !strings.Contains(err.Error(), "nothere") {
		t.Fatalf("the compiler's message is lost: %v", err)
	}
	long := strings.Repeat("Paragraph.\n\n", 600)
	if pics, cut, err = p.typst(t.Context(), long, 1, 1200); err != nil || !cut || len(pics) != readerMaxPictures {
		t.Fatalf("a long document: %d pictures, cut %v, %v", len(pics), cut, err)
	}
	pics, err = p.svg(t.Context(), `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 40 20"><rect width="20" height="20"/></svg>`)
	if err != nil || len(pics) != 1 || ink(pics[0]) == 0 {
		t.Fatalf("svg: %v", err)
	}
}
