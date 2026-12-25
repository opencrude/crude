package app

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/prompthistory"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/app/shellstart"
	"crude/core"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport/remote"
	"crude/internal/testpdf"
	"crude/tui"
	"crude/tui/imagepreview"
	"crude/types/control"
	"crude/types/setting"
	"crude/workspace"
)

const liveExam = `#set page(width: 612pt, height: 792pt, margin: 54pt)
#set text(size: 13pt)
= Practice sheet

*Exercise 1.* Solve for $x$. Show each step.
$ 2 x^2 - 7 x + 3 = 0 $
#v(170pt)
*Exercise 2.* Find the exact value.
$ integral_0^1 x e^x dif x $`

const liveSketchPage = `#set page(width: 612pt, height: 792pt, margin: 54pt)
#set text(size: 13pt)
*Exercise 3.* Draw a horse in this box.
#v(10pt)
#rect(width: 460pt, height: 380pt, stroke: 1pt)`

// A text document: one question and one formula that does not compile.
const liveHomework = `= Homework

*1.* Find the derivative of $f(x) = x^2 sin(x)$.

*Answer.*

*2.* The sum of the first $n$ numbers:

$ sum_(k=1)^n k = frac(n (n + 1), 2 $
`

// liveReaderFileTools lets the model edit files. It then has no Full Access:
// the user of the test answers each request.
func liveReaderFileTools() bool { return os.Getenv("CRUDE_READER_FILE_TOOLS") == "1" }

// liveReaderConfig keeps one account in memory. It has no refresh token, so
// the test cannot replace the user's own sign-in.
func liveReaderConfig(t *testing.T) FileConfig {
	t.Helper()
	path := os.Getenv("CRUDE_READER_CONFIG")
	if path == "" {
		t.Skip("requires an explicit live account")
	}
	source, err := loadFileConfigFrom(path)
	if !filepath.IsAbs(path) || err != nil {
		t.Fatal("cannot read live configuration")
	}
	account, ok := source.Accounts[os.Getenv("CRUDE_READER_ACCOUNT")]
	model := os.Getenv("CRUDE_READER_MODEL")
	if !ok || model == "" || !strings.HasPrefix(account.Connection.ProviderURL, "https://") {
		t.Fatal("select one HTTPS account and a model")
	}
	account = provider.CloneAccount(account)
	if account.OAuth != nil {
		if account.OAuth.ExpiresAt <= time.Now().Add(20*time.Minute).Unix() {
			t.Fatal("sign in again first")
		}
		account.OAuth.RefreshToken = ""
	}
	off, on := false, true
	main := session.CategoryConfig{AccountID: account.ID, Model: model, Policy: "default", ThinkingEffort: os.Getenv("CRUDE_READER_THINKING"),
		ModelSupportsTools: true, ModelModalities: []string{"image"}, AllowedTools: []string{"crude_commands", "crude_control"}}
	if liveReaderFileTools() {
		main.AllowedTools = append(main.AllowedTools, "read_file", "edit_file")
	}
	agents := session.AgentsConfig{ActiveProfile: "reader", Profiles: map[string]session.ProfileConfig{"reader": {MultiAgent: &off, TurnLogs: &off,
		Categories: map[string]session.CategoryConfig{session.CategoryDefault: main}}}}
	return FileConfig{Accounts: map[string]provider.Account{account.ID: account}, Agents: &agents, Network: source.Network, TurnLogsEnabled: &off,
		UI:     &setting.UI{UseNerdFont: &on, ShowIcons: &on},
		Memory: &setting.Memory{AutoRecall: "off", AutoExtract: "off", Consolidation: "off"}}
}

// scannedPage turns Typst into pixels, so that only a picture shows its text.
func scannedPage(t *testing.T, source string) *image.Gray {
	t.Helper()
	art, err := imagepreview.TypesetArtwork(t.Context(), nil, source, imagepreview.TypstOptions{Display: true}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	size := image.Pt(int(art.W*2), int(art.H*2))
	ink, err := art.Draw(t.Context(), size, image.Rectangle{Max: size})
	if err != nil {
		t.Fatal(err)
	}
	page := image.NewGray(image.Rectangle{Max: size})
	draw.Draw(page, page.Rect, image.White, image.Point{}, draw.Src)
	draw.Draw(page, page.Rect, ink, image.Point{}, draw.Over)
	return page
}

// TestLiveReaderAgent is a real model in the real interface. It has only
// Crude's own commands and a scanned exam that was made for this test. Drive
// it with scripts/tuishot: CRUDE_CAPTURE_EVIDENCE receives "turn N" after each
// answer. CRUDE_READER_TRACE receives the commands and results as JSON lines.
func TestLiveReaderAgent(t *testing.T) {
	fc := liveReaderConfig(t)
	home, root := t.TempDir(), t.TempDir()
	for _, name := range []string{"CRUDE_HOME", "HOME", "USERPROFILE"} {
		t.Setenv(name, home)
	}
	t.Setenv("CRUDE_READER_CONFIG", "")
	path := filepath.Join(root, "exam.pdf")
	exam := testpdf.Pictures(612, 792, scannedPage(t, liveExam), scannedPage(t, liveSketchPage))
	if err := os.WriteFile(path, exam, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "homework.typ"), []byte(liveHomework), 0o600); err != nil {
		t.Fatal(err)
	}
	application, err := New(Opts{FC: fc, Home: home, ProjectDir: root})
	if err != nil {
		t.Fatal("cannot create private app")
	}
	var ws *workspace.Workspace
	runtime, err := core.New(func(root string) (*workspace.Workspace, error) {
		var err error
		ws, err = application.newWorkspace(root, &appLogger{})
		return ws, err
	}, filepath.Join(home, "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = runtime.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
	defer cancel()
	dial := func(ctx context.Context, id string) (*coreclient.Client, error) {
		server, wire := net.Pipe()
		go func() { _ = core.ServeConnection(ctx, runtime, server) }()
		return coreclient.Dial(ctx, coreclient.SingleCarrier(wire), id)
	}
	client, err := dial(ctx, "reader-live")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached); err != nil {
		t.Fatal(err)
	}
	var created workspace.NewSessionResult
	if err := client.Call(ctx, attached.WorkspaceID, coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{}, &created); err != nil || created.Error != "" {
		t.Fatal("session creation failed", err)
	}
	backend := ws.BackendSession(created.SessionID)
	backend.SetYolo(!liveReaderFileTools()) // the model has no tool outside this window
	done := make(chan string, 32)
	followLiveAgentCompletions(t, client, attached.WorkspaceID, done)
	go func() {
		for turn := 1; ; turn++ {
			select {
			case <-done:
				appendLiveLine(os.Getenv("CRUDE_CAPTURE_EVIDENCE"), fmt.Sprintf("turn %d", turn))
			case <-ctx.Done():
				return
			}
		}
	}()

	port, err := remote.Attach(ctx, remote.Options{Root: root, Dial: dial})
	if err != nil {
		t.Fatal("cannot connect the interface")
	}
	defer func() { _ = port.Close() }()
	terminal, err := tui.Start(port, shellstart.ProviderPresets(), prompthistory.New(), &appLogger{}, tui.WithOrchestrator(created.OrchID))
	if err != nil {
		t.Fatal("cannot start the interface")
	}
	port.StartReplica()
	closed := make(chan struct{})
	go func() { terminal.Wait(); close(closed) }()
	select {
	case <-closed:
	case <-ctx.Done():
		terminal.Stop()
		<-closed
		t.Error("the interface was not closed in time")
	}

	edits, pictures := 0, 0
	calls := map[string]provider.ToolCall{}
	for _, row := range backend.MessagesWithMeta() {
		for _, call := range row.Msg.ToolCalls {
			calls[call.ID] = call
		}
		if row.Msg.Role != "tool" {
			if text := row.Msg.ContentString(); text != "" {
				traceLiveReader(row, row.Msg.Role, "", text)
			}
			continue
		}
		call := calls[row.Msg.ToolCallID]
		if call.Function.Name == "crude_control" {
			written, seen := readerEvidence(call.Function.Arguments, row.Msg.ContentString())
			edits += written
			pictures += seen
		}
		traceLiveReader(row, call.Function.Name, call.Function.Arguments, row.Msg.ContentString())
	}
	t.Logf("%d annotation requests, %d pictures", edits, pictures)
	if !liveReaderFileTools() && (edits == 0 || pictures == 0) {
		t.Error("the model did not look at the page and write on it")
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(exam) {
		t.Error("the PDF file changed")
	}
}

func readerEvidence(arguments, text string) (edits, pictures int) {
	var in struct {
		Command string `json:"command"`
	}
	// A picture's receipt is followed by its reference and snapshot
	// description. Only the leading JSON value is the control result.
	var result control.Result
	if json.Unmarshal([]byte(arguments), &in) != nil ||
		json.NewDecoder(strings.NewReader(text)).Decode(&result) != nil || result.State != control.Applied {
		return 0, 0
	}
	switch in.Command {
	case "reader.annotate":
		return 1, 0 // The optional verification picture is not a page read.
	case "reader.picture":
		return 0, len(result.Attachments)
	}
	return 0, 0
}

func TestReaderEvidenceWithSnapshotDescription(t *testing.T) {
	const result = `{"state":"applied","attachments":["ref-page"]}` + "\nReference [exam.pdf page 1] (ref-page): image/png attachment."
	if edits, pictures := readerEvidence(`{"command":"reader.picture"}`, result); edits != 0 || pictures != 1 {
		t.Fatal("a page read with an attachment was not counted")
	}
	if edits, pictures := readerEvidence(`{"command":"reader.annotate"}`, result); edits != 1 || pictures != 0 {
		t.Fatal("a verification picture must not substitute for reading the page")
	}
	if edits, pictures := readerEvidence(`{"command":"reader.annotate"}`, `{"state":"pending"}`); edits != 0 || pictures != 0 {
		t.Fatal("a pending request is not a completed edit")
	}
}

func traceLiveReader(row sessiondb.MessageWithMeta, name, arguments, text string) {
	line, _ := json.Marshal(map[string]any{"at": row.CreatedAt, "name": name, "arguments": arguments, "text": text})
	appendLiveLine(os.Getenv("CRUDE_READER_TRACE"), string(line))
}

func appendLiveLine(path, line string) {
	if path == "" {
		return
	}
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.WriteString(line + "\n")
		_ = f.Close()
	}
}
