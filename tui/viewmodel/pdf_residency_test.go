package viewmodel

import (
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func liveHeap() int64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.HeapAlloc)
}

// Every PDF tab that was read once keeps its document and its place, but only
// the newest of them keep pictures. Memory must not grow with each open tab.
func TestManyOpenPDFsShareOneMemoryBudget(t *testing.T) {
	app := askCrudeApp(t, 200, 60, nil)
	app.terminals.images = terminalImageState{supported: true, cellWidth: 12, cellHeight: 26}
	const books = 12
	var heap [books + 1]int64
	for i := range books {
		path := writePDFFixture(t, app.ws.RootPath(), fmt.Sprintf("book-%02d.pdf", i), 20+i)
		sink := openPDFFromTree(t, app, path)
		app.refreshPaneImageGraphics()
		app.View()
		view := app.activePDFView()
		pumpPDF(t, app, sink, func() bool {
			return view != nil && view.State().State == "ready" && len(view.AppendImagePlacements(nil)) > 0
		})
		// Everything that the workers draw arrives, as in the program.
		quiet := func() {
			got := map[string]int{}
			for limit := time.Now().Add(20 * time.Second); ; {
				if time.Now().After(limit) {
					t.Fatalf("the program never rests: %v", got)
				}
				select {
				case msg := <-sink:
					got[fmt.Sprintf("%T", msg)]++
					_, cmd := app.Update(msg)
					runAppCommand(t, app, cmd)
					app.View()
				case <-time.After(150 * time.Millisecond):
					return
				}
			}
		}
		quiet()
		for range 3 {
			pdfKey(t, app, tea.KeyPressMsg{Code: tea.KeyPgDown})
			quiet()
		}
		heap[i+1] = liveHeap()
		t.Logf("%2d PDFs: %4d MB", i+1, heap[i+1]>>20)
	}
	if out := os.Getenv("CRUDE_HEAP_PROFILE"); out != "" {
		f, _ := os.Create(out)
		_ = pprof.WriteHeapProfile(f)
		_ = f.Close()
	}
	if grown := heap[books] - heap[books/2]; grown > 48<<20 {
		t.Fatalf("%d more PDFs took %d MB", books-books/2, grown>>20)
	}
}
