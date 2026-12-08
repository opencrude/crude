package remote

import (
	"fmt"
	"testing"

	"crude/core/coreprotocol"
	"crude/insight/facts"
	"crude/types/insight"
)

func benchDiagnosticBatch(path string, per int, id string) insight.Diagnostics {
	rv := 3
	d := insight.Diagnostics{ID: id, WireVersion: 3, ReportedVersion: &rv, Binding: "exact-version", State: insight.Provisional, Freshness: insight.FreshCurrent,
		Boundary: insight.Boundary{Source: insight.Source{WorkspaceGeneration: "wsgen", DocumentID: "doc-" + path, Path: path, Lifetime: "LIFETIME123", Revision: 4, Kind: "canonical"},
			Context:  insight.Context{ID: "file:///home/user/project|5f88d5f2f8d9fb5ae011e57ff253b2379a3c7d2642929fde28dbeb2c74847b4a", Root: "/home/user/project", Generation: 77, UnknownInputs: []string{"Complete dependency and build graph has not been established.", "Inherited environment and toolchain identity are not fully tracked.", "Executable digest is unverified; tool identity describes launch configuration only."}},
			Producer: insight.Producer{InstanceID: "OCVNU6RJNNNDQU5BRZRJLFAT7D", Provider: "gopls", ToolIdentity: "launch-config:file:///home/user/project|5f88d5f2f8d9fb5ae011e57ff253b2379a3c7d2642929fde28dbeb2c74847b4a"}}}
	for i := range per {
		d.Diagnostics = append(d.Diagnostics, insight.LSPDiagnostic{Line: i * 3, Col: 4, EndLine: i * 3, EndCol: 9, Severity: 2, Message: "result of fmt.Sprintf call not used: this is a typical analyzer message", Source: "unusedresult", Code: "unusedresult"})
	}
	return d
}

// One edit changes one file's result in a dense workspace: core log, wire,
// shell mirror and shell reader.
func BenchmarkDiagnosticChangeOneFile(b *testing.B) {
	for _, shape := range [][2]int{{100, 2}, {1000, 4}, {4096, 8}} {
		b.Run(fmt.Sprintf("files=%d/per=%d", shape[0], shape[1]), func(b *testing.B) {
			core, mirror := facts.NewPathLog(), facts.NewPathLog()
			for f := range shape[0] {
				path := fmt.Sprintf("/home/user/project/pkg%03d/file_%04d.go", f/20, f)
				core.Put(path, "k0", benchDiagnosticBatch(path, shape[1], "id0"))
			}
			mirror.Apply(core.Since(insight.DiagnosticCursor{}))
			reader := mirror.Since(insight.DiagnosticCursor{}).Cursor
			path := "/home/user/project/pkg000/file_0000.go"
			b.ResetTimer()
			var size int
			for i := 0; i < b.N; i++ {
				core.Put(path, fmt.Sprint(i), benchDiagnosticBatch(path, shape[1], fmt.Sprint(i)))
				out := coreprotocol.LSPResult{Diagnostics: core.Since(mirror.Cursor())}
				body, _ := coreprotocol.Marshal(&out)
				size = len(body)
				var got coreprotocol.LSPResult
				if err := coreprotocol.Decode(body, &got); err != nil {
					b.Fatal(err)
				}
				mirror.Apply(got.Diagnostics)
				changes := mirror.Since(reader)
				reader = changes.Cursor
				if len(changes.Changed) != 1 {
					b.Fatal(len(changes.Changed))
				}
			}
			b.ReportMetric(float64(size), "bytes")
		})
	}
}
