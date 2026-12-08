package lspclient

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"crude/insight/catalog"

	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
)

func commandDiagnosticFixture() *catalog.DiagnosticCommand {
	return &catalog.DiagnosticCommand{Command: "fixture.readDiagnostic", Requests: []json.RawMessage{json.RawMessage(`["${document_uri}"]`)},
		Success: "success", Items: "body", Start: "start", End: "end", Line: "line", Character: "offset", PositionBase: 1,
		Message: "text", Code: "code", Category: "category", Source: "fixture", Severity: map[string]uint32{"error": 1}}
}

func TestCorrelatedCommandReportSupersedesVersionlessPush(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "file.fixture")
	l := protocolIntegration(t, "pull-command-report", root)
	l.commandDiagnostics = commandDiagnosticFixture()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := l.Start(ctx); err != nil {
		t.Fatal(err)
	}
	v := openTestFile(t, l, ctx, path, "fixture", "a😀b")
	report, settled := l.AwaitDiagnostics(ctx, path)
	if !settled || report.ReportedVersion == nil || *report.ReportedVersion != v || len(report.Diagnostics) != 1 ||
		report.Diagnostics[0].Col != 1 || report.Diagnostics[0].EndCol != 3 || report.Diagnostics[0].Code != "19" {
		t.Fatalf("initial command report did not match the sent version: %+v settled=%v", report, settled)
	}
	boundary := testBoundary(path)
	boundary.Source.Revision++
	v, err := l.UpdateFile(ctx, path, "ready", boundary)
	if err != nil {
		t.Fatal(err)
	}
	report, settled = l.AwaitDiagnostics(ctx, path)
	if !settled || report.ReportedVersion == nil || *report.ReportedVersion != v || len(report.Diagnostics) != 0 {
		t.Fatalf("empty response did not replace the old finding: %+v settled=%v", report, settled)
	}
	l.updateDiagnostics(l.launch, protocol.URIFromPath(path), nil, []protocol.Diagnostic{{Message: "late versionless finding"}})
	after, settled := l.AwaitDiagnostics(ctx, path)
	if !settled || after.Sequence != report.Sequence || len(after.Diagnostics) != 0 {
		t.Fatalf("an uncorrelated push displaced a request response: %+v", after)
	}
}

func TestDiagnosticCommandRejectsMissingAndMalformedReports(t *testing.T) {
	recipe := commandDiagnosticFixture()
	for _, invalid := range []string{`null`, `{}`, `{"success":false,"body":[]}`, `{"success":true,"body":null}`, `{"success":true,"body":[{}]}`} {
		if _, err := decodeCommandDiagnostics(json.RawMessage(invalid), recipe); err == nil {
			t.Fatalf("accepted an unusable report: %s", invalid)
		}
	}
	if part, err := decodeCommandDiagnostics(json.RawMessage(`{"success":true,"body":[]}`), recipe); err != nil || len(part.diags) != 0 {
		t.Fatalf("did not accept a real empty report: %+v %v", part, err)
	}
}
