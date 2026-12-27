package viewstate

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"

	"crude/text/indentation"
	"crude/tui/editor"
	"crude/tui/screens/pdfview"
	"crude/tui/textsource"
	"crude/types/openwork"
)

// The core keeps one record of what is open in a project (openwork). This file
// turns that record into the view of a new window, and turns what a window
// shows into the actions of its user.

// The choices for an agent in the shared record.
const (
	agentOpen    = "open"
	agentPutAway = "put-away" // with its subagents
	agentTabOnly = "tab-closed"
)

// filePlace is the value of an open file: where it was last shown.
type filePlace struct {
	PDF         *pdfview.Place       `json:"pdf,omitempty"`
	Place       *textsource.Place    `json:"place,omitempty"`
	Indentation *indentation.Choices `json:"indentation,omitempty"`
	Folds       *editor.FoldMemory   `json:"folds,omitempty"`
}

// sharedLayout is how a window arranges what is open.
type sharedLayout struct {
	Panes         []sharedPane `json:"panes,omitempty"`
	Tree          *PaneNode    `json:"tree,omitempty"`
	ActivePane    int          `json:"active_pane,omitempty"`
	SelectedAgent string       `json:"selected_agent,omitempty"`
	AgentShown    bool         `json:"agent_shown,omitempty"`
}

type sharedPane struct {
	Files  []string `json:"files,omitempty"`
	Active string   `json:"active,omitempty"`
}

// Work is what one window told the core so far. The zero value is a window that
// has not restored anything.
type Work struct {
	// expected has the files that the window opens by itself at its start.
	// Opening them is not an action of the user.
	expected map[string]bool
	files    map[string]string // files that were open here, with their place
	active   string
	agents   map[string]string // choices that the core has
	listed   map[string]bool   // agents that had a choice here at the last report
	selected string
	layout   string
	window   string
}

// Restore builds the view of a new window. What is open comes from the record,
// so a file that somebody closed later stays closed. own is how this terminal
// arranged and selected it before, so several windows that restart together, or
// a phone that loads its page again, each come back to their own place. A
// terminal without its own memory looks like the window that was used last.
func Restore(own Memory, record openwork.Record) (Memory, Work) {
	work := Work{expected: map[string]bool{}, files: map[string]string{}, agents: map[string]string{}}
	if record.Last == 0 {
		// Nobody has used the shared record yet: this terminal's own memory is
		// the latest that is known, and its first report fills the record.
		return own, work
	}
	view := own
	if own.Version != Format {
		var window Memory
		if json.Unmarshal([]byte(record.Window), &window) == nil && window.Version == Format && validToolLayout(window.Layout) {
			view = window
		} else {
			view = Memory{Version: Format, Layout: own.Layout}
		}
	}
	work.window = record.Window

	view.MinimizedAgents, view.OpenedAgents, view.MinimizedAgentTabs = nil, nil, nil
	for _, id := range openwork.Oldest(record.Agents) {
		choice := record.Agents[id].Value
		work.agents[id] = choice
		switch choice {
		case agentOpen:
			view.OpenedAgents = append(view.OpenedAgents, id)
		case agentTabOnly:
			view.MinimizedAgentTabs = append(view.MinimizedAgentTabs, id)
		default:
			view.MinimizedAgents = append(view.MinimizedAgents, id)
		}
	}

	layout := layoutOf(own)
	if own.Version != Format && json.Unmarshal([]byte(record.Layout), &layout) != nil {
		layout = sharedLayout{}
	}
	view.SelectedAgent, view.AgentShown = "", false
	if work.agents[layout.SelectedAgent] == agentOpen {
		view.SelectedAgent, view.AgentShown = layout.SelectedAgent, layout.AgentShown
	}
	work.selected = view.SelectedAgent
	restorePanes(&view, layout, record.Files)
	for i := range view.Settings {
		if view.Settings[i].Pane >= max(1, len(view.Panes)) {
			view.Settings[i].Pane = 0
		}
	}
	for _, pane := range view.Panes {
		for _, path := range pane.Files {
			work.expected[path] = true
		}
	}
	if view.ActivePane < len(view.Panes) {
		work.active = view.Panes[view.ActivePane].Active
	}
	return view, work
}

func layoutOf(view Memory) sharedLayout {
	layout := sharedLayout{Tree: view.PaneLayout, ActivePane: view.ActivePane, SelectedAgent: view.SelectedAgent, AgentShown: view.AgentShown}
	for _, pane := range view.Panes {
		layout.Panes = append(layout.Panes, sharedPane{Files: pane.Files, Active: pane.Active})
	}
	return layout
}

func restorePanes(view *Memory, layout sharedLayout, files map[string]openwork.Entry) {
	view.Panes, view.PaneLayout, view.ActivePane = nil, nil, 0
	placed := map[string]bool{}
	panes := make([]Pane, len(layout.Panes))
	// chosen has the panes that showed a file. Another pane showed a chat or
	// the home, and a file does not take that place.
	chosen := make([]bool, len(layout.Panes))
	for i, saved := range layout.Panes {
		for _, path := range saved.Files {
			if _, open := files[path]; !open || slices.Contains(panes[i].Files, path) || len(panes[i].Files) == MaxFilesPerPane {
				continue
			}
			panes[i].Files = append(panes[i].Files, path)
			placed[path] = true
		}
		chosen[i] = saved.Active != ""
		if panes[i].Active = saved.Active; !slices.Contains(panes[i].Files, saved.Active) {
			panes[i].Active = ""
		}
	}
	tree, active := layout.Tree, layout.ActivePane
	if len(panes) == 0 || tree == nil || active < 0 || active >= len(panes) {
		panes, tree, active, chosen = []Pane{{}}, &PaneNode{}, 0, []bool{!layout.AgentShown}
		clear(placed)
	}
	// Files that another window opened come last, behind what this layout shows.
	var rest []string
	for _, path := range openwork.Oldest(files) {
		if !placed[path] {
			rest = append(rest, path)
		}
	}
	room := MaxFilesPerPane - len(panes[active].Files)
	rest = rest[max(0, len(rest)-room):]
	panes[active].Files = append(panes[active].Files, rest...)

	// A pane that lost its last file to a close elsewhere goes with it.
	for i := range panes {
		if i < len(layout.Panes) && len(layout.Panes[i].Files) > 0 && len(panes[i].Files) == 0 && len(panes) > 1 {
			panes, tree, active = dropPane(panes, tree, active, i)
			chosen = slices.Delete(chosen, i, i+1)
			break
		}
	}
	any := false
	for i := range panes {
		pane := &panes[i]
		any = any || len(pane.Files) > 0
		if pane.Active == "" && len(pane.Files) > 0 && chosen[i] {
			pane.Active = pane.Files[len(pane.Files)-1]
		}
		for _, path := range pane.Files {
			var place filePlace
			if json.Unmarshal([]byte(files[path].Value), &place) != nil {
				continue
			}
			set(&pane.PDF, path, place.PDF)
			set(&pane.Places, path, place.Place)
			set(&pane.Indentation, path, place.Indentation)
			if place.Folds != nil {
				set(&pane.Folds, path, &place.Folds)
			}
		}
	}
	if !any && len(panes) == 1 {
		return
	}
	view.Panes, view.PaneLayout, view.ActivePane = panes, tree, active
	if !ValidPanes(*view) {
		// Places are a convenience. The open files are what matters.
		for i := range panes {
			panes[i] = Pane{Files: panes[i].Files, Active: panes[i].Active}
		}
		if !ValidPanes(*view) {
			view.Panes, view.PaneLayout, view.ActivePane = nil, nil, 0
		}
	}
}

func set[T any](to *map[string]T, key string, value *T) {
	if value == nil {
		return
	}
	if *to == nil {
		*to = make(map[string]T)
	}
	(*to)[key] = *value
}

// dropPane removes one leaf; its sibling takes the room.
func dropPane(panes []Pane, tree *PaneNode, active, gone int) ([]Pane, *PaneNode, int) {
	var without func(*PaneNode) *PaneNode
	without = func(node *PaneNode) *PaneNode {
		if node == nil {
			return nil
		}
		if !node.Split {
			switch {
			case node.Leaf == gone:
				return nil
			case node.Leaf > gone:
				return &PaneNode{Leaf: node.Leaf - 1}
			}
			return node
		}
		first, second := without(node.First), without(node.Second)
		if first == nil {
			return second
		}
		if second == nil {
			return first
		}
		return &PaneNode{Split: true, Direction: node.Direction, Fraction: node.Fraction, First: first, Second: second}
	}
	if active > gone || active == len(panes)-1 {
		active = max(0, active-1)
	}
	return slices.Delete(slices.Clone(panes), gone, gone+1), without(tree), active
}

// Report compares what the window shows with what it told the core before. It
// returns the actions since then and the state after them; keep that state only
// when the core has the report.
func (w Work) Report(view Memory, shown Shown) (openwork.Change, Work) {
	next := w
	next.expected = maps.Clone(w.expected)
	next.files, next.listed = make(map[string]string, len(shown.Files)), make(map[string]bool)
	next.agents = maps.Clone(w.agents)
	if next.agents == nil {
		next.agents = make(map[string]string)
	}
	change := openwork.Change{Open: make(map[string]string), Place: make(map[string]string), Agents: make(map[string]string)}

	places := make(map[string]string)
	layout := layoutOf(view)
	for _, pane := range view.Panes {
		for _, path := range pane.Files {
			places[path] = placeOf(pane, path)
		}
	}
	for _, path := range shown.Files {
		place := cmp.Or(places[path], w.files[path])
		before, known := w.files[path]
		switch {
		case !known && !w.expected[path]:
			change.Open[path] = place
		case known && before != place:
			change.Place[path] = place
		}
		delete(next.expected, path)
		next.files[path] = place
	}
	if !shown.Starting {
		next.expected = nil
	}
	for path := range w.files {
		if _, still := next.files[path]; !still {
			change.Close = append(change.Close, path)
		}
	}
	for _, path := range shown.Opened {
		// It opened at the start of the window and closed before the first report.
		if _, still := next.files[path]; !still && w.expected[path] {
			change.Close = append(change.Close, path)
			delete(next.expected, path)
		}
	}
	slices.Sort(change.Close)
	// Going to a file is an action. It opens the file for everybody again, also
	// when another window closed it. The window itself selects a file while it
	// opens its files, and after a close; that is not an action.
	_, stays := next.files[w.active]
	landed := w.active != "" && !stays
	if !shown.Starting && view.ActivePane >= 0 && view.ActivePane < len(view.Panes) {
		if active := view.Panes[view.ActivePane].Active; active != w.active {
			next.active = active
			if place, here := next.files[active]; here && !landed {
				change.Open[active] = place
				delete(change.Place, active)
			}
		}
	}

	choose := func(ids []string, choice string) {
		for _, id := range ids {
			next.listed[id] = true
			if next.agents[id] != choice {
				next.agents[id], change.Agents[id] = choice, choice
			}
		}
	}
	choose(view.OpenedAgents, agentOpen)
	choose(view.MinimizedAgents, agentPutAway)
	choose(view.MinimizedAgentTabs, agentTabOnly)
	for id := range w.listed {
		// A finished or removed agent goes back to no choice.
		if !next.listed[id] {
			delete(next.agents, id)
			change.Agents[id] = ""
		}
	}
	if view.SelectedAgent != w.selected {
		next.selected = view.SelectedAgent
		if next.agents[view.SelectedAgent] == agentOpen && !shown.Starting {
			change.Agents[view.SelectedAgent] = agentOpen
		}
	}

	if raw, err := json.Marshal(layout); err == nil && string(raw) != w.layout && !shown.Starting {
		next.layout, change.Layout = string(raw), string(raw)
	}
	if !shown.Phone {
		if raw, err := json.Marshal(windowOf(view)); err == nil && string(raw) != w.window {
			next.window, change.Window = string(raw), string(raw)
		}
	}
	return change, next
}

// Shown is what the view record does not say about a window.
type Shown struct {
	// Files has every open file, also in floating windows.
	Files []string
	// Opened has every file that was open here since the window started. A file
	// that could not open is not in it, so it is not taken for a closed file.
	Opened []string
	// Starting is true while the window still opens the files that it had.
	Starting bool
	// Phone keeps the sidebar and panel choices of a small screen away from
	// the next desktop window.
	Phone bool
}

// windowOf is the part of a view that a terminal without its own choices
// takes over: sidebar, panel sizes and similar.
func windowOf(view Memory) Memory {
	view.Panes, view.PaneLayout, view.ActivePane = nil, nil, 0
	view.Settings, view.SettingsScope = nil, ""
	view.MinimizedAgents, view.OpenedAgents, view.MinimizedAgentTabs = nil, nil, nil
	view.FoldedAgents, view.UnfoldedAgents = nil, nil
	view.SelectedAgent, view.AgentShown = "", false
	if view.BeforeSettings != "" {
		view.Activity, view.SidebarHidden = view.BeforeSettings, view.BeforeSettingsHidden
		view.BeforeSettings, view.BeforeSettingsHidden = "", false
	}
	return view
}

func placeOf(pane Pane, path string) string {
	var place filePlace
	if p, ok := pane.PDF[path]; ok {
		place.PDF = &p
	}
	if p, ok := pane.Places[path]; ok {
		place.Place = &p
	}
	if c, ok := pane.Indentation[path]; ok {
		place.Indentation = &c
	}
	place.Folds = pane.Folds[path]
	if raw, err := json.Marshal(place); err == nil && len(raw) > len("{}") {
		return string(raw)
	}
	return ""
}
