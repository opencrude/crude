package viewmodel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/tui/screens/notebookview"
	"crude/types/control"
)

func TestNotebookControlTargetsExactSharedView(t *testing.T) {
	sh := kernelPickerShell(t, 120, 34)
	m := sh.app
	ed := m.editorForTab(m.Win.ActiveTab().ID)
	id := ed.DocumentState().DocumentID
	call := func(cmd string, input any) control.Result {
		return productRequest(t, m, "notebook."+cmd, id, "", input, nil)
	}
	list := productRequest(t, m, "notebook.list", "", "", struct{}{}, nil)
	if id == "" || list.Fault != nil || !strings.Contains(string(list.Output), "run.ipynb") {
		t.Fatalf("list: %s %+v", list.Output, list.Fault)
	}
	tab := m.Win.ActiveTab().ID
	settleNotebookStatus(t, sh, ed.ActionToken)
	got := call("status", map[string]any{"tab_id": tab})
	var state struct {
		View     notebookview.RunStatus `json:"view"`
		Revision uint64                 `json:"document_revision"`
	}
	if got.Fault != nil || json.Unmarshal(got.Output, &state) != nil || state.View.Selected != "first" || state.View.Token == "" {
		t.Fatalf("status: %s %+v", got.Output, got.Fault)
	}
	args := map[string]any{"tab_id": tab, "document_revision": state.Revision, "view_token": state.View.Token, "cell": "first"}
	if r := call("select", args); r.State != control.Applied {
		t.Fatalf("select: %+v", r.Fault)
	}
	if r := call("run", args); r.Fault == nil || r.Fault.Code != control.Stale {
		t.Fatal("a second controller could reuse the old view token")
	}
	if r := productRequest(t, m, "notebook.status", "other", "", map[string]any{"tab_id": tab}, nil); r.Fault == nil {
		t.Fatal("foreign resource was retargeted")
	}
}

// The opt-in kernel environment exercises real execution through the
// semantic action, not the keyboard shortcut or a kernel mock.
func TestNotebookControlRunsConnectedCell(t *testing.T) {
	python := notebookPython(t)
	t.Setenv("PATH", filepath.Dir(python)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("JUPYTER_PATH", notebookJupyterPath)
	sh := kernelPickerShell(t, 120, 34)
	m := sh.app
	tab := m.Win.ActiveTab().ID
	ed := m.editorForTab(tab)
	nb := m.activeNotebook()
	remoteJourneyUntil(t, []remoteJourneyShell{sh}, func() bool { return nb.RunStatus(ed.ActionToken()).Ready })
	status := nb.RunStatus(ed.ActionToken())
	state := ed.DocumentState()
	args := map[string]any{"tab_id": tab, "document_revision": state.Revision, "view_token": status.Token, "cell": "first"}
	if got := productRequest(t, m, "notebook.run", state.DocumentID, "", args, nil); got.State != control.Admitted {
		t.Fatalf("run: %s %+v", got.State, got.Fault)
	}
	remoteJourneyUntilWithin(t, []remoteJourneyShell{sh}, 65*time.Second, func() bool {
		_ = m.View()
		v := nb.RunStatus(ed.ActionToken())
		return v.KernelID != "" && v.After > 0 && v.Running == 0 && v.Queued == 0 && strings.Contains(ed.Value(), `"execution_count": 1`) && strings.Count(ed.Value(), "42") == 1
	})
}

// settleNotebookStatus waits until kernel discovery finished and the view
// token stayed the same for a short quiet period. Discovery and an automatic
// kernel start are asynchronous, and each one changes the token.
func settleNotebookStatus(t *testing.T, sh remoteJourneyShell, editorToken func() string) {
	t.Helper()
	nb := sh.app.activeNotebook()
	last, since := "", time.Now()
	remoteJourneyUntil(t, []remoteJourneyShell{sh}, func() bool {
		_ = sh.app.View()
		status := nb.RunStatus(editorToken())
		if !status.Ready || status.Token != last {
			last, since = status.Token, time.Now()
			return false
		}
		return time.Since(since) >= 100*time.Millisecond
	})
}
