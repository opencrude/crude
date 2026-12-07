package langserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/insight/catalog"
	"crude/lsp/lspclient"
	"crude/lsp/lspclient/lspclienttest"
	"crude/types/insight"
	"crude/types/setting"
)

type diskPullFixtureRuntime struct{ *lspclienttest.Runtime }
type diskPullFixtureClient struct{ *lspclienttest.Client }

func (r diskPullFixtureRuntime) NewClient(spec setting.LSPServerSpec, root string, admit func() error) lspclient.Client {
	return &diskPullFixtureClient{r.Runtime.NewClient(spec, root, admit).(*lspclienttest.Client)}
}

func (*diskPullFixtureClient) PullDiskDiagnostics(_ context.Context, _, _ string) (insight.DiagnosticPublication, error) {
	return insight.DiagnosticPublication{Diagnostics: []insight.LSPDiagnostic{
		{Message: "Closed file analyzer warning", Severity: insight.DiagWarning},
	}}, nil
}

func TestCatalogDiskPullDoesNotOpenFilesOrLoseItsReportToAPush(t *testing.T) {
	pack := t.TempDir()
	t.Setenv("CRUDE_TEST_ANALYSIS_TARGET", "local")
	data := strings.Replace(lspclienttest.FixturePack, `"diagnostic_scope": "project"`,
		`"diagnostic_scope": "project", "diagnostic_disk_pull": ["fixturelang"], "disk_pull_platform": {
			"filename": "-(local|other)\\.fxl$", "environment": "CRUDE_TEST_ANALYSIS_TARGET"
		}`, 1)
	if err := os.WriteFile(filepath.Join(pack, "disk-pull.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if problems := catalog.UsePacks(pack); len(problems) != 0 {
		t.Fatal(problems)
	}
	t.Cleanup(func() { catalog.UsePacks(filepath.Join(pack, "none")) })
	m, base, root := probeManager(t)
	m.SetRuntime(diskPullFixtureRuntime{base})
	s := m.Settings()
	s.ProjectCheck = setting.ProjectCheckAlways
	m.SetSettings(s)
	path := filepath.Join(root, "unopened-local.fxl")
	foreign := filepath.Join(root, "first-other.fxl")
	writeTree(t, filepath.Join(root, "fixture.project"), "project")
	writeTree(t, path, "source")
	writeTree(t, foreign, "foreign source")
	startProjectCheck(t, m, root, map[string][]string{"fixturelang": {foreign, path}})
	awaitProjectFact(t, m, path)
	awaitProjectCheckEnd(t, m)
	client := base.Snapshot()[0]
	if calls := client.Snapshot(); len(calls) != 0 {
		t.Fatalf("disk pull changed the server's open files: %v", calls)
	}
	if batch, ok := m.FileDiagnostics(foreign); ok {
		t.Fatalf("a background pull published a report for an incompatible target: %+v", batch)
	}
	// Target rules affect only requests the scheduler initiates.
	client.EmitUnopened(foreign, insight.LSPDiagnostic{Message: "Server-owned cross-target report", Severity: insight.DiagError})
	if batch, ok := m.FileDiagnostics(foreign); !ok || len(batch.Diagnostics) != 1 ||
		batch.Diagnostics[0].Message != "Server-owned cross-target report" {
		t.Fatalf("an unsolicited server report was lost: %+v", batch)
	}
	// This server's native diagnostic pass has only a subset of the rules.
	client.EmitUnopened(path)
	batch, ok := m.FileDiagnostics(path)
	if !ok || !batch.FromProjectCheck() || len(batch.Diagnostics) != 1 ||
		batch.Diagnostics[0].Message != "Closed file analyzer warning" {
		t.Fatalf("native push replaced the fuller disk report: %+v", batch)
	}
}
