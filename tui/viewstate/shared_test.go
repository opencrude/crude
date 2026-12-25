package viewstate

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"crude/tui/screens/pdfview"
	"crude/types/openwork"
)

// window is the part of a window that its user can see: open files in one or
// two panes, the selected file, and the agents.
type window struct {
	view   Memory
	work   Work
	opened []string
}

func (w *window) files() []string {
	var all []string
	for _, pane := range w.view.Panes {
		all = append(all, pane.Files...)
	}
	return all
}

// save is the report that a window sends by itself, some time after an action.
func (w *window) save(t *testing.T, record *openwork.Record) {
	t.Helper()
	change, next := w.work.Report(w.view, Shown{Files: w.files(), Opened: w.opened})
	if err := record.Apply(change); err != nil {
		t.Fatal(err)
	}
	w.work = next
}

func start(record openwork.Record) *window {
	view, work := Restore(Memory{}, record)
	view.Version = Format
	view.Layout = DefaultToolLayout()
	if len(view.Panes) == 0 {
		view.Panes, view.PaneLayout = []Pane{{}}, &PaneNode{}
	}
	w := &window{view: view, work: work}
	w.opened = w.files()
	return w
}

// Many people use the same project from many windows. Whatever they do, and
// whenever their windows save, start and stop: a file is open for the next
// window exactly when the last action on it opened it.
func TestTheLatestActionDecidesWhatIsOpen(t *testing.T) {
	for seed := range uint64(400) {
		rng := rand.New(rand.NewPCG(seed, 7))
		var record openwork.Record
		windows := []*window{start(record)}
		open := map[string]bool{}  // the simple truth
		agent := map[string]bool{} // agent is open
		var log []string
		say := func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) }
		check := func() {
			t.Helper()
			next := start(record)
			want := slices.Sorted(maps.Keys(open))
			got := slices.Sorted(slices.Values(next.files()))
			if !slices.Equal(got, want) {
				t.Fatalf("seed %d: a new window opens %v, want %v\n%v", seed, got, want, log)
			}
			for id, shown := range agent {
				if slices.Contains(next.view.OpenedAgents, id) != shown {
					t.Fatalf("seed %d: agent %s open = %v, want %v\n%v", seed, id, !shown, shown, log)
				}
			}
			if !ValidPanes(next.view) && len(next.files()) > 0 {
				t.Fatalf("seed %d: broken layout %+v", seed, next.view)
			}
		}
		for range 60 {
			n := rng.IntN(len(windows))
			w := windows[n]
			path := fmt.Sprintf("/p/%d", rng.IntN(6))
			id := fmt.Sprintf("agent-%d", rng.IntN(3))
			pane := &w.view.Panes[w.view.ActivePane]
			here := slices.IndexFunc(w.view.Panes, func(p Pane) bool { return slices.Contains(p.Files, path) })
			switch rng.IntN(9) {
			case 0, 1: // open, or select what is open here
				if here < 0 {
					pane.Files = append(pane.Files, path)
					here = w.view.ActivePane
				}
				if here == w.view.ActivePane && w.view.Panes[here].Active == path {
					continue // it already has the selection: nothing happens
				}
				w.view.ActivePane, w.view.Panes[here].Active = here, path
				open[path] = true
				say("%d opens %s", n, path)
			case 2, 3: // close
				if here < 0 {
					continue
				}
				p := &w.view.Panes[here]
				p.Files = slices.DeleteFunc(p.Files, func(f string) bool { return f == path })
				if p.Active == path {
					// The next tab gets the selection, as in the product. The
					// user did not ask for it, so it opens nothing.
					p.Active = ""
					if len(p.Files) > 0 {
						p.Active = p.Files[0]
					}
				}
				delete(open, path)
				say("%d closes %s", n, path)
			case 4: // scroll: the place moves, nothing opens
				if here >= 0 {
					p := &w.view.Panes[here]
					if p.PDF == nil {
						p.PDF = map[string]pdfview.Place{}
					}
					p.PDF[path] = pdfview.Place{Page: rng.IntN(90), Version: "v"}
					say("%d scrolls %s", n, path)
				}
			case 5: // split
				if len(w.view.Panes) == 1 {
					w.view.Panes = append(w.view.Panes, Pane{})
					w.view.PaneLayout = &PaneNode{Split: true, Direction: "row", Fraction: .5, First: &PaneNode{}, Second: &PaneNode{Leaf: 1}}
					w.view.ActivePane = 1
					say("%d splits", n)
				}
			case 6: // an agent
				shown := rng.IntN(2) == 0
				w.view.OpenedAgents = slices.DeleteFunc(w.view.OpenedAgents, func(a string) bool { return a == id })
				w.view.MinimizedAgents = slices.DeleteFunc(w.view.MinimizedAgents, func(a string) bool { return a == id })
				was := w.work.agents[id]
				if shown {
					w.view.OpenedAgents = append(w.view.OpenedAgents, id)
				} else {
					w.view.MinimizedAgents = append(w.view.MinimizedAgents, id)
				}
				if (was == agentOpen) != shown || was == "" {
					agent[id] = shown
				}
				say("%d agent %s open=%v", n, id, shown)
			case 7: // a new window, from this or another place
				windows = append(windows, start(record))
				say("window %d starts", len(windows)-1)
			case 8: // a window ends without closing anything
				if len(windows) > 1 {
					windows = slices.Delete(windows, n, n+1)
					say("window %d ends", n)
				}
				check()
				continue
			}
			w.save(t, &record)
			// Another window saves for a reason of its own. It has nothing to
			// say, so it changes nothing.
			windows[rng.IntN(len(windows))].save(t, &record)
			check()
		}
	}
}

func TestRestoreKeepsTheLayoutOfTheLastUsedWindow(t *testing.T) {
	var record openwork.Record
	left := start(record)
	left.view.Panes = []Pane{{Files: []string{"/p/a", "/p/b"}, Active: "/p/a"}, {Files: []string{"/p/c"}, Active: "/p/c"}}
	left.view.PaneLayout = &PaneNode{Split: true, Direction: "column", Fraction: .3, First: &PaneNode{}, Second: &PaneNode{Leaf: 1}}
	left.view.ActivePane = 1
	left.save(t, &record)

	next := start(record)
	if len(next.view.Panes) != 2 || next.view.ActivePane != 1 || next.view.PaneLayout.Fraction != .3 || next.view.Panes[0].Active != "/p/a" {
		t.Fatalf("layout: %+v", next.view)
	}
	// Another person closes the only file of the second pane.
	next.view.Panes[1] = Pane{}
	next.view.Panes, next.view.PaneLayout, next.view.ActivePane = next.view.Panes[:1], &PaneNode{}, 0
	next.save(t, &record)
	// The first window is still open and moves its divider: its layout is now
	// the latest, but the closed file does not come back.
	left.view.PaneLayout.Fraction = .6
	left.save(t, &record)
	last := start(record)
	if got := last.files(); !slices.Equal(got, []string{"/p/a", "/p/b"}) || len(last.view.Panes) != 1 {
		t.Fatalf("a closed file or its empty pane came back: %+v", last.view.Panes)
	}
	// Now its user works in that file, so it is open again.
	left.view.ActivePane = 0
	left.save(t, &record)
	left.view.ActivePane = 1
	left.save(t, &record)
	if got := start(record).files(); !slices.Contains(got, "/p/c") {
		t.Fatalf("the file in use is not open: %v", got)
	}
}

// The first start after the update has no shared record yet.
func TestTheFirstWindowBringsItsOwnMemory(t *testing.T) {
	own := Memory{Version: Format, Layout: DefaultToolLayout(), OpenedAgents: []string{"a"}, Panes: []Pane{{Files: []string{"/p/a"}, Active: "/p/a"}}, PaneLayout: &PaneNode{}}
	var record openwork.Record
	view, work := Restore(own, record)
	if !slices.Equal(view.Panes[0].Files, []string{"/p/a"}) {
		t.Fatalf("%+v", view)
	}
	first := &window{view: view, work: work}
	first.save(t, &record)
	if next := start(record); !slices.Equal(next.files(), []string{"/p/a"}) || !slices.Equal(next.view.OpenedAgents, []string{"a"}) {
		t.Fatalf("%+v", next.view)
	}
}

// Two windows restart together, for example with the core. Each comes back to
// its own arrangement and selection, with what the project has open now.
func TestEachTerminalReturnsToItsOwnPlace(t *testing.T) {
	var record openwork.Record
	left := start(record)
	left.view.Panes = []Pane{{Files: []string{"/p/a", "/p/b"}, Active: "/p/a"}}
	left.view.OpenedAgents, left.view.SelectedAgent, left.view.AgentShown = []string{"x", "y"}, "x", true
	left.save(t, &record)
	right := start(record)
	right.view.Panes[0].Files = append(right.view.Panes[0].Files, "/p/c")
	right.view.Panes[0].Active, right.view.SelectedAgent = "/p/c", "y"
	right.save(t, &record)

	view, work := Restore(left.view, record)
	back := &window{view: view, work: work, opened: view.Panes[0].Files}
	if view.Panes[0].Active != "/p/a" || view.SelectedAgent != "x" || !view.AgentShown || !slices.Equal(back.files(), []string{"/p/a", "/p/b", "/p/c"}) {
		t.Fatalf("the left window lost its place: %+v", view)
	}
	// Coming back is not an action.
	if change, _ := back.work.Report(back.view, Shown{Files: back.files(), Opened: back.opened}); len(change.Open)+len(change.Agents)+len(change.Close) != 0 {
		t.Fatalf("a restart counted as an action: %+v", change)
	}
	// A chat was on the screen: no file takes its place.
	chat := left.view
	chat.Panes = []Pane{{Files: []string{"/p/a", "/p/b"}}}
	if view, _ := Restore(chat, record); view.Panes[0].Active != "" || !view.AgentShown || len(view.Panes[0].Files) != 3 {
		t.Fatalf("a file replaced the chat: %+v", view)
	}
	// The place is gone when somebody closed it.
	right.view.Panes[0].Files = []string{"/p/b", "/p/c"}
	right.view.OpenedAgents, right.view.MinimizedAgents = []string{"y"}, []string{"x"}
	right.save(t, &record)
	if view, _ = Restore(back.view, record); view.SelectedAgent != "" || slices.Contains(view.Panes[0].Files, "/p/a") {
		t.Fatalf("closed work came back: %+v", view)
	}
}
