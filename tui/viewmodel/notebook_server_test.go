package viewmodel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"crude/agent/session"
	"crude/core/shellport"
	"crude/internal/network"
	"crude/internal/providersim"
	"crude/tui/ui"
	"crude/workspace"
	"crude/workspace/kernelruntime"
)

func notebookPython(t *testing.T) string {
	t.Helper()
	prefix := os.Getenv("CRUDE_TEST_JUPYTER_ENV")
	if prefix == "" || testing.Short() {
		t.Skip("set CRUDE_TEST_JUPYTER_ENV to an isolated Jupyter Server + ipykernel environment")
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(prefix, "Scripts", "python.exe")
	}
	return filepath.Join(prefix, "bin", "python")
}

// The token travels over an anonymous pipe, not argv, the environment, a
// browser-launch file or a log. The server only reports its ephemeral port.
func startNotebookServer(t *testing.T) (string, string) {
	t.Helper()
	python := notebookPython(t)
	prefix := filepath.Dir(filepath.Dir(python))
	token := make([]byte, 32)
	_, _ = rand.Read(token)
	secret := hex.EncodeToString(token)
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Minute)
	cmd := exec.CommandContext(ctx, python, "-I", "-c", `
import os, sys
from jupyter_server.serverapp import ServerApp
from traitlets.config import Config
c = Config()
c.IdentityProvider.token = sys.stdin.readline().strip()
c.ServerApp.ip = '127.0.0.1'
c.ServerApp.port = 0
c.ServerApp.open_browser = False
c.ServerApp.no_browser_open_file = True
c.ServerApp.base_url = '/test/'
a = ServerApp.instance(config=c)
a.write_server_info_file = lambda: None
a.initialize([])
a.start_app()
# ServerApp queues its bind on this loop. Publish readiness after it runs.
a.io_loop.add_callback(lambda: print(a.port,flush=True))
a.start_ioloop()
`)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "JUPYTER_CONFIG_DIR="+cmd.Dir, "JUPYTER_RUNTIME_DIR="+cmd.Dir, "JUPYTER_DATA_DIR="+cmd.Dir, "JUPYTER_PATH="+filepath.Join(prefix, "share", "jupyter"), "PATH="+filepath.Dir(python)+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Stdin = strings.NewReader(secret + "\n")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stop()
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		stop()
		t.Fatal(err)
	}
	var base string
	t.Cleanup(func() {
		defer stop()
		if base != "" {
			notebookAPI(t, base, secret, "shutdown")
		}
		timer := time.AfterFunc(10*time.Second, stop)
		defer timer.Stop()
		if err := cmd.Wait(); err != nil {
			t.Errorf("Jupyter Server exit: %v", err)
		}
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	port, e := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || e != nil || port <= 0 {
		stop()
		t.Fatal("Jupyter Server did not announce a port")
	}
	base = "http://127.0.0.1:" + strconv.Itoa(port) + "/test/"
	return base, secret
}

func notebookAPI(t *testing.T, base, secret, api string) int {
	t.Helper()
	method := "GET"
	if api == "shutdown" {
		method = "POST"
	}
	req, _ := http.NewRequest(method, base+"api/"+api, nil)
	if secret != "" {
		req.Header.Set("Authorization", "token "+secret)
	}
	res, err := network.Application.Client(5 * time.Second).Do(req)
	if err != nil {
		t.Error("Jupyter unavailable")
		return 0
	}
	defer res.Body.Close()
	if api == "kernels" && secret != "" {
		var rows []json.RawMessage
		if json.NewDecoder(res.Body).Decode(&rows) != nil || len(rows) != 0 {
			t.Error("Jupyter still has a kernel after shutdown")
		}
	}
	return res.StatusCode
}

func kernelPickerShell(t *testing.T, w, h int) remoteJourneyShell {
	t.Helper()
	return kernelShellAt(t, w, h, "http://127.0.0.1:9")
}

func kernelShellAt(t *testing.T, w, h int, endpoint string) remoteJourneyShell {
	t.Helper()
	return kernelProjectShell(t, w, h, endpoint, t.TempDir())
}

func kernelProjectShell(t *testing.T, w, h int, endpoint, root string) remoteJourneyShell {
	t.Helper()
	path := writeNotebookFixture(t, root, "run.ipynb")
	if t.Name() == "TestNotebookPickerVisual" && os.Getenv("CRUDE_VISUAL_NOTEBOOK_SYNTAX") == "1" {
		fixture := strings.ReplaceAll(oneCellNotebook, `"python"`, `"C++"`)
		fixture = strings.ReplaceAll(strings.ReplaceAll(fixture, "Python 3", "C++"), "python3", "cpp")
		fixture = strings.Replace(fixture, `"print(40 + 2)"`, `"// A sample cell\n", "int count = 42;\n", "auto label = \"hello\";"`, 1)
		if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
			t.Fatal(err)
		}
	}
	core := remoteJourneyRuntimeConfig(t, endpoint, func(cfg *session.Config) {
		profile := cfg.Agents.Profiles["default"]
		role := profile.Categories[session.CategoryErrand]
		role.ModelSupportsTools = true
		profile.Categories[session.CategoryErrand] = role
	}, func(ws *workspace.Workspace) { grantSemanticFixture(t, ws) })
	shell := newRemoteJourneyShell(t, core, root)
	paneJourneySize(shell.app, w, h)
	openNotebookFromTree(t, shell.app, path)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return shell.app.activeNotebook() != nil })
	return shell
}

func pickNotebookItem(t *testing.T, sh remoteJourneyShell, list, label string) {
	t.Helper()
	app := sh.app
	remoteJourneyUntil(t, []remoteJourneyShell{sh}, func() bool {
		_ = app.View()
		l, ok := app.mainHost().Component(ui.NewID(app.activeNotebook().ID(), list)).(*ui.List)
		if !ok {
			return false
		}
		for i, it := range l.Items() {
			if it.Label == label && it.Selectable() {
				pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyHome})
				for n := 0; l.SelectedIndex() != i && n < len(l.Items()); n++ {
					pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyDown})
				}
				if l.SelectedIndex() != i {
					t.Fatalf("cannot reach %s in %s, focus %s", label, list, app.mainHost().Focused())
				}
				return true
			}
		}
		return false
	})
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
}

func openKernelPicker(t *testing.T, sh remoteJourneyShell) {
	t.Helper()
	pressNotebookKey(t, sh.app, tea.KeyPressMsg{Code: 'p', Text: "p"})
	st, _, _ := sh.app.contextMenuLevel(0)
	if st == nil {
		t.Fatal("P did not open the menu of the notebook")
	}
	for _, section := range st.Sections {
		for _, group := range section.Items {
			if group.Label != "Kernel" {
				continue
			}
			for _, item := range group.Submenu.Sections[0].Items {
				if item.Label == "Choose kernel…" {
					pressNotebookKey(t, sh.app, tea.KeyPressMsg{Code: tea.KeyEscape})
					item.Action()
				}
			}
		}
	}
	_ = sh.app.View()
}

func TestNotebookKernelPrompts(t *testing.T) {
	for _, w := range []int{135, 50} {
		t.Run(strconv.Itoa(w), func(t *testing.T) {
			sh := kernelPickerShell(t, w, 22)
			app := sh.app
			openKernelPicker(t, sh)
			pickNotebookItem(t, sh, "kernels", "Jupyter server…")
			if app.TextPrompt == nil {
				t.Fatal("missing server prompt")
			}
			app.Update(tea.PasteMsg{Content: "https://example.invalid/?token=do-not-show"})
			_, field := app.textPromptField()
			if field == nil || !field.TextSecret() || field.Semantics().Value != "" || !strings.Contains(field.Value(), "do-not-show") || strings.Contains(ansi.Strip(app.View().RenderContent()), "do-not-show") {
				t.Fatal("the dialog did not accept and mask the URL")
			}
			pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEsc})
			pickNotebookItem(t, sh, "kernels", "Set up with Errand…")
			if !app.overlayHost.IsOpen("notebook-setup") {
				t.Fatal("missing setup confirmation")
			}
			pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
			if len(app.errand.orders) != 0 || app.overlayHost.IsOpen("notebook-setup") {
				t.Fatal("default setup action must cancel")
			}
		})
	}
}

func TestNotebookKernelSetupReachesWorkspaceErrand(t *testing.T) {
	orders := make(chan string, 1)
	server := providersim.New(t)
	server.Respond(func(req providersim.Request) providersim.Turn {
		for _, message := range req.Messages {
			if message.Role != "user" {
				continue
			}
			text := simulatedText(message.Parts)
			if strings.Contains(text, "<kernel_setup_task>") {
				select {
				case orders <- text:
				default:
				}
			}
		}
		return simulatedAnswer("Setup checked.")
	})
	sh := kernelShellAt(t, 100, 30, server.BaseURL(providersim.Chat))
	app := sh.app
	openKernelPicker(t, sh)
	pickNotebookItem(t, sh, "kernels", "Set up with Errand…")
	if _, human, err := app.describeLocalControl(shellControlHost{window: app.overlayHost.Window(kernelSetupOverlay)}, ui.ConfirmButtonID(0), ui.ConfirmActionYes, ui.ControlOperation{Verb: "activate"}); err != nil || !human {
		t.Fatal("setup consent must be human-only")
	}
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyLeft})
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	remoteJourneyUntil(t, []remoteJourneyShell{sh}, func() bool { return app.workspaceErrandAgent() != "" && len(orders) > 0 })
	order := <-orders
	if !strings.Contains(order, "<language>python</language>") || strings.Contains(order, "print(40 + 2)") || strings.Contains(order, "?token=") {
		t.Fatal("the setup order must contain the language, not cell source or credentials")
	}
	if activeNotebookText(t, app) != oneCellNotebook {
		t.Fatal("setup ran a cell or edited the notebook")
	}
}

// Only the model is simulated. The workspace agent runs the real installer
// under the temporary project. The picker and notebook use the remote port.
func TestNotebookKernelSetupInstallsAndRuns(t *testing.T) {
	python := notebookPython(t)
	root := t.TempDir()
	data := filepath.Join(root, "kernel-env", "share", "jupyter")
	t.Setenv("JUPYTER_PATH", data)
	t.Setenv("PATH", filepath.Dir(python)+string(os.PathListSeparator)+os.Getenv("PATH"))
	const install = "python -I -m ipykernel install --prefix=kernel-env --name=crude-fixture --display-name=FixturePython"
	server := simulatedChat(t,
		errandToolReply("execute_command", map[string]any{
			"command": install,
		}, 1),
		simulatedAnswer("Select Refresh kernels. Choose FixturePython."))
	sh := kernelProjectShell(t, 100, 30, server.BaseURL(providersim.Chat), root)
	app := sh.app
	openKernelPicker(t, sh)
	pickNotebookItem(t, sh, "kernels", "Set up with Errand…")
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyLeft})
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	// Setup consent is not tool approval. Exercise the ordinary one-shot
	// confirmation for this isolated fixture's exact simulated command.
	allowed := false
	remoteJourneyUntilWithin(t, []remoteJourneyShell{sh}, time.Minute, func() bool {
		if !allowed && len(app.agents.prompts) != 0 {
			app.tickAgentPrompts(time.Now())
			_ = app.View()
		}
		if prompt := app.agents.prompt; !allowed && prompt != nil {
			req := prompt.request
			if req.kind != agentPromptConfirmation || req.agentID != app.workspaceErrandAgent() || req.tool != "execute_command" || req.target != install {
				t.Fatalf("unexpected setup request: %q %q", req.tool, req.target)
			}
			allowed = true
			pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyTab})
			pressNotebookKey(t, app, tea.KeyPressMsg{Code: 'y', Text: "y"})
		}
		id := app.workspaceErrandAgent()
		return id != "" && app.agentStatus(id) == "finished"
	})
	if _, err := os.Stat(filepath.Join(data, "kernels", "crude-fixture", "kernel.json")); err != nil {
		t.Fatal(err)
	}
	openKernelPicker(t, sh)
	pickNotebookItem(t, sh, "kernels", "Refresh kernels")
	pickNotebookItem(t, sh, "kernels", "FixturePython")
	if !strings.Contains(activeNotebookText(t, app), "crude-fixture") || strings.Contains(activeNotebookText(t, app), "42") {
		t.Fatal("setup must select the installed spec without executing the notebook")
	}
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl})
	remoteJourneyUntilWithin(t, []remoteJourneyShell{sh}, 65*time.Second, func() bool {
		return strings.Count(activeNotebookText(t, app), "42") == 1
	})
	port := app.ws.(shellport.NotebookKernels)
	running, err := port.ListKernels(t.Context())
	if err != nil || len(running) != 1 || running[0].Spec != "crude-fixture" || running[0].Source.Remote {
		t.Fatal("the cell did not use the installed local kernel")
	}
	openKernelPicker(t, sh)
	pickNotebookItem(t, sh, "kernels", "Shut down kernel")
	remoteJourneyUntil(t, []remoteJourneyShell{sh}, func() bool {
		return app.activeNotebook().RunStatus("").KernelID == ""
	})
	if running, err := port.ListKernels(t.Context()); err != nil || len(running) != 0 {
		t.Fatal("the local kernel did not shut down")
	}
}

func TestNotebookAuthenticatedServer(t *testing.T) {
	base, secret := startNotebookServer(t)
	if status := notebookAPI(t, base, "", "kernels"); status != 403 && status != 401 {
		t.Fatalf("unauthenticated status %d", status)
	}
	sh := kernelPickerShell(t, 120, 36)
	app := sh.app
	k := app.ws.(shellport.NotebookKernels)
	openKernelPicker(t, sh)
	pickNotebookItem(t, sh, "kernels", "Jupyter server…")
	if app.TextPrompt == nil {
		t.Fatal("missing URL prompt")
	}
	app.Update(tea.PasteMsg{Content: base + "lab?token=" + secret})
	if strings.Contains(app.View().RenderContent(), secret) {
		t.Fatal("credential in prompt")
	}
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	remoteJourneyUntil(t, []remoteJourneyShell{sh}, func() bool { return strings.Contains(ansi.Strip(app.View().RenderContent()), "Server · 127.0.0.1") })
	specs, err := k.KernelSpecs(t.Context(), kernelruntime.SourceRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var target kernelruntime.Spec
	for _, sp := range specs {
		if sp.Source.Remote && sp.Name == "python3" {
			target = sp
		}
	}
	if target.Source.ID == "" {
		t.Fatal("no server kernel")
	}
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !strings.Contains(app.activeNotebook().Status(), target.Source.Label) || activeNotebookText(t, app) != oneCellNotebook {
		t.Fatal("source selection changed bytes or lost the host")
	}
	pressNotebookKey(t, app, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl})
	remoteJourneyUntilWithin(t, []remoteJourneyShell{sh}, 65*time.Second, func() bool { return strings.Contains(activeNotebookText(t, app), "42") })
	if strings.Count(activeNotebookText(t, app), "42") != 1 || !strings.Contains(ansi.Strip(app.View().RenderContent()), "42") {
		t.Fatal("expected a single rendered result")
	}
	running, err := k.ListKernels(t.Context())
	if err != nil || len(running) != 1 || running[0].Source != target.Source {
		t.Fatal("unexpected kernel identity", err)
	}
	id := running[0].ID
	page, err := k.KernelEvents(t.Context(), kernelruntime.EventsRequest{Kernel: id})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal([]any{running, specs, page, app.activeNotebook().Status(), activeNotebookText(t, app)})
	if bytes.Contains(data, []byte(secret)) || bytes.Contains(data, []byte("?token=")) {
		t.Fatal("credential in shell data")
	}
	reply, err := k.CompleteCode(t.Context(), id, "import o", 8)
	if err != nil || !slices.Contains(reply.Matches, "os") {
		t.Fatal("completion", err)
	}
	if err = k.InterruptKernel(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	next, err := k.RestartKernel(t.Context(), id)
	if err != nil || next.Generation != 2 {
		t.Fatal("restart", err)
	}
	// Use the fresh channel generation, and route input back over stdin. The
	// deadline finds a lost reply; it is not a speed limit. A busy runner
	// took more than 20 seconds to start the restarted kernel's Python.
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	run, err := k.ExecuteCell(ctx, kernelruntime.ExecuteRequest{Kernel: id, CellID: "stdin-check", Code: `print("answer:", input("Value: "))`, AllowStdin: true})
	if err != nil {
		t.Fatal(err)
	}
	answered, finished := false, false
	var stream string
	for after := page.Next; !finished; {
		events, err := k.KernelEvents(ctx, kernelruntime.EventsRequest{Kernel: id, After: after, WaitMs: 2000})
		if err != nil {
			t.Fatal(err)
		}
		after = events.Next
		for _, event := range events.Events {
			if event.RunID != run.RunID {
				continue
			}
			if event.Generation != next.Generation {
				t.Fatal("wrong generation")
			}
			switch event.MsgType {
			case "input_request":
				if answered || k.AnswerKernelInput(ctx, id, run.RunID, "blue") != nil {
					t.Fatal("could not answer input once")
				}
				answered = true
			case "stream":
				var v struct{ Text string }
				if json.Unmarshal(event.Content, &v) != nil {
					t.Fatal("invalid stream")
				}
				stream += v.Text
			case kernelruntime.MsgRunState:
				finished = event.State == kernelruntime.RunDone
			}
		}
	}
	if !answered || strings.TrimSpace(stream) != "answer: blue" {
		t.Fatal("input did not reach the restarted server kernel")
	}
	if err = k.ShutdownKernel(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if notebookAPI(t, base, secret, "kernels") != 200 {
		t.Fatal("server inventory unavailable")
	}
	if _, err = k.KernelSpecs(t.Context(), kernelruntime.SourceRequest{Forget: target.Source.ID}); err != nil {
		t.Fatal(err)
	}
}

func TestNotebookPickerVisual(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_NOTEBOOK_PICKER") != "1" {
		t.Skip("dedicated terminal capture")
	}
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	sh := kernelPickerShell(t, w, h)
	nerd := os.Getenv("CRUDE_VISUAL_NERD") == "1"
	sh.app.Theme.Tree.Config.UseNerdFont = &nerd
	sh.app.rootHost.SetTheme(sh.app.Theme)
	openKernelPicker(t, sh)
	program := tea.NewProgram(&quitOnF9{App: sh.app}, tea.WithWidthMethod(ansi.GraphemeWidth))
	sh.app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
}
