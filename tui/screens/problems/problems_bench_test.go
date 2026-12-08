package problems

import (
	"fmt"
	"testing"

	"crude/tui/ui"
)

// A changed result replaces the Problems model; dense workspaces must still
// rebuild within a frame. 4,096 files × 8 problems took 173 ms before wrapped
// lines, tag widths and header counts were cached per rebuild.
func BenchmarkProblemsSetModel(b *testing.B) {
	for _, files := range []int{100, 1000, 4096} {
		b.Run(fmt.Sprintf("files=%d", files), func(b *testing.B) {
			var list []Problem
			for f := range files {
				for i := range 8 {
					list = append(list, Problem{Path: fmt.Sprintf("/p/pkg%d/file%d.go", f/20, f), Folder: fmt.Sprintf("pkg%d", f/20), Line: i * 3, Col: 4, Severity: Warning, Message: "result of fmt.Sprintf call not used: this is a typical analyzer message", Source: "unusedresult"})
				}
			}
			s := New(nil)
			s.Layout(ui.LayoutContext{}, ui.Rect{W: 160, H: 20})
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				s.SetModel(Model{Problems: list, Checked: true})
			}
		})
	}
}

func BenchmarkProblemsCheckStatus(b *testing.B) {
	list := make([]Problem, 4096)
	for i := range list {
		list[i] = Problem{Path: fmt.Sprintf("/p/file%d.go", i), Severity: Warning, Message: "A finding"}
	}
	screen := New(nil)
	screen.SetModel(Model{Problems: list, Checked: true})
	b.ResetTimer()
	for range b.N {
		screen.SetCheckStatus(Status{Text: "Restricted mode"}, true, true, true)
	}
}
