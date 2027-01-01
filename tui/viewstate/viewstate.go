// Package viewstate owns the private shell workspace view record and its validation.
package viewstate

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"crude/insight/syntax"
	"crude/internal/clientstate"
	"crude/text/indentation"
	"crude/tui/editor"
	"crude/tui/screens/activitybar"
	"crude/tui/screens/pdfview"
	"crude/tui/textsource"
	"crude/types/openwork"
)

// Memory is what one window shows of a workspace. The private client profile
// (clientstate) keeps it for this terminal: sidebar, sizes, folds and similar.
// Which files and agents are open comes from the project's shared record
// (shared.go), because the same person can return from another terminal.
type Memory struct {
	Version            int        `json:"version"`
	Layout             ToolLayout `json:"layout"`
	MinimizedAgents    []string   `json:"minimized_agents,omitempty"`
	OpenedAgents       []string   `json:"opened_agents,omitempty"`
	MinimizedAgentTabs []string   `json:"minimized_agent_tabs,omitempty"`
	SelectedAgent      string     `json:"selected_agent,omitempty"`
	// AgentShown reports that its chat was the page on the screen.
	AgentShown bool `json:"agent_shown,omitempty"`
	// FoldedAgents and UnfoldedAgents are the families this person closed
	// and opened. Any other family is open only while a subagent works.
	FoldedAgents       []string            `json:"folded_agents,omitempty"`
	UnfoldedAgents     []string            `json:"unfolded_agents,omitempty"`
	ShowHiddenFiles    *bool               `json:"show_hidden_files,omitempty"`
	SidebarHidden      bool                `json:"sidebar_hidden,omitempty"`
	Activity           string              `json:"activity,omitempty"`
	GitBranchFavorites map[string][]string `json:"git_branch_favorites,omitempty"`
	// BeforeSettings is the displaced tool while the Settings sidebar is open.
	BeforeSettings       string `json:"before_settings,omitempty"`
	BeforeSettingsHidden bool   `json:"before_settings_hidden,omitempty"`
	// Panes is the editor work this client had open in each docked pane,
	// in visual left-to-right, top-to-bottom order. PaneLayout restores the
	// split tree that held them.
	Panes      []Pane         `json:"panes,omitempty"`
	PaneLayout *PaneNode      `json:"pane_layout,omitempty"`
	ActivePane int            `json:"active_pane,omitempty"`
	Settings   []SettingsPage `json:"settings,omitempty"`
	// SettingsScope is the scope the Settings pages showed: application or
	// workspace. Empty means application.
	SettingsScope string `json:"settings_scope,omitempty"`
	// FileSort is the order this client chose in file windows; absent is
	// folders first by name.
	FileSort *FileSort `json:"file_sort,omitempty"`
}

// FileSort is a file window's sort order. An unknown key is ignored.
type FileSort struct {
	Key          string `json:"key"`
	Descending   bool   `json:"descending,omitempty"`
	FoldersFirst bool   `json:"folders_first,omitempty"`
}

// The keys of FileSort.
const (
	FileSortName     = "name"
	FileSortModified = "modified"
	FileSortSize     = "size"
	FileSortType     = "type"
)

// Pane is one docked pane's open documents and selected document.
type Pane struct {
	PDF         map[string]pdfview.Place       `json:"pdf,omitempty"`
	Places      map[string]textsource.Place    `json:"places,omitempty"`
	Indentation map[string]indentation.Choices `json:"indentation,omitempty"`
	Folds       map[string]*editor.FoldMemory  `json:"folds,omitempty"`
	Files       []string                       `json:"files,omitempty"`
	Active      string                         `json:"active,omitempty"`
}

// PaneNode is one node of a saved pane tree. A leaf names its pane
// by index; a split names its axis and the divider fraction.
type PaneNode struct {
	Leaf      int       `json:"leaf,omitempty"`
	Split     bool      `json:"split,omitempty"`
	Direction string    `json:"direction,omitempty"`
	Fraction  float64   `json:"fraction,omitempty"`
	First     *PaneNode `json:"first,omitempty"`
	Second    *PaneNode `json:"second,omitempty"`
}

// ToolViewState is one sidebar destination's geometry and list position.
type ToolViewState struct {
	Width     int      `json:"width,omitempty"`
	Filter    string   `json:"filter,omitempty"`
	Selection string   `json:"selection,omitempty"`
	Offset    int      `json:"offset,omitempty"`
	Collapsed []string `json:"collapsed,omitempty"`
}

// ToolLayout is this client's rail order, sidebar views and panel heights.
type ToolLayout struct {
	DetailsOpen  bool                     `json:"details_open,omitempty"`
	DetailsWidth int                      `json:"details_width,omitempty"`
	Rail         []string                 `json:"rail"`
	Views        map[string]ToolViewState `json:"views,omitempty"`
	PanelHeights map[string]int           `json:"panel_heights,omitempty"`
}

// DefaultToolLayout returns fresh sidebar geometry and the initial reorderable rail entries.
func DefaultToolLayout() ToolLayout {
	return ToolLayout{Rail: []string{"files", "agents", "workspaces"}, Views: make(map[string]ToolViewState), PanelHeights: make(map[string]int)}
}

func removeRetiredCapabilityViews(memory *Memory) bool {
	retired := func(id string) bool { return id == "skills" || id == "mcp" }
	count := len(memory.Layout.Rail) + len(memory.Layout.Views)
	memory.Layout.Rail = slices.DeleteFunc(memory.Layout.Rail, retired)
	for id := range memory.Layout.Views {
		if retired(id) {
			delete(memory.Layout.Views, id)
		}
	}
	changed := count != len(memory.Layout.Rail)+len(memory.Layout.Views)
	if retired(memory.Activity) {
		memory.Activity = "files"
		changed = true
	}
	return changed
}

// validToolLayout rejects a record no current shell could have written.
func validToolLayout(layout ToolLayout) bool {
	if layout.DetailsWidth != 0 && (layout.DetailsWidth < 28 || layout.DetailsWidth > 64) {
		return false
	}
	known := DefaultToolLayout().Rail
	seen := make(map[string]bool)
	for _, id := range layout.Rail {
		if !slices.Contains(known, id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	for id, view := range layout.Views {
		if _, ok := activitybar.ViewFromID(id); !ok || view.Width < 0 || view.Width > 1000 || view.Offset < 0 || len(view.Filter)+len(view.Selection) > 4096 {
			return false
		}
	}
	for _, height := range layout.PanelHeights {
		if height < 0 || height > 1000 {
			return false
		}
	}
	return true
}

// Format identifies the saved view record schema.
const Format = 1
const viewMemoryIOTimeout = 5 * time.Second

// A window that closes waits for its last report, but not for a lost link.
const sharedTimeout = 3 * time.Second

// Store serializes this shell's writes for one workspace binding.
// A write older than the last stored version is dropped, so a slow debounced
// save can never land after the teardown flush.
type Store struct {
	mu          sync.Mutex
	client      *clientstate.Store
	attachment  clientstate.Attachment
	workspaceID string
	written     uint64

	shared Shared
	// work is what the core knows from this window; ready is false until the
	// window read the shared record once.
	work  Work
	ready bool
}

// Shared is the core's record of what is open in the project.
type Shared interface {
	OpenWork(context.Context) (openwork.Record, error)
	ReportOpenWork(context.Context, openwork.Change) error
}

// ErrNotReported means that the terminal has its own choices saved, but the
// core did not get the report about open files and agents.
var ErrNotReported = errors.New("the core did not record what is open")

// NewStore binds version-ordered view writes to one private workspace profile
// and to the project's shared record. A nil shared keeps everything private.
func NewStore(client *clientstate.Store, attachment clientstate.Attachment, workspaceID string, shared Shared) *Store {
	if client == nil {
		return nil
	}
	return &Store{client: client, attachment: attachment, workspaceID: workspaceID, shared: shared}
}

// Load builds the view of a new window. Call off Update.
func (s *Store) Load() (Memory, error) {
	if s == nil {
		return Memory{}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	own, err := s.loadOwn()
	if s.shared == nil {
		return own, err
	}
	view, sharedErr := s.restore(own)
	return view, errors.Join(err, sharedErr)
}

func (s *Store) restore(own Memory) (Memory, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sharedTimeout)
	defer cancel()
	record, err := s.shared.OpenWork(ctx)
	if err != nil {
		return own, err
	}
	var view Memory
	view, s.work = Restore(own, record)
	s.ready = true
	return view, nil
}

// loadOwn reads this terminal's memory. A missing record is the default view.
func (s *Store) loadOwn() (Memory, error) {
	ctx, cancel := context.WithTimeout(context.Background(), viewMemoryIOTimeout)
	defer cancel()
	raw, err := s.client.LoadViewMemory(ctx, s.attachment, s.workspaceID)
	if errors.Is(err, clientstate.ErrNotFound) {
		return Memory{}, nil
	}
	if err != nil {
		return Memory{}, err
	}
	var memory Memory
	if err := json.Unmarshal(raw, &memory); err != nil {
		return Memory{}, err
	}
	if memory.Version != Format {
		return Memory{}, nil
	}
	changed := removeRetiredCapabilityViews(&memory)
	if !validToolLayout(memory.Layout) {
		return Memory{}, errors.New("the saved layout is not valid")
	}
	if !ValidPanes(memory) {
		// Keep the client's other choices; only the unusable pane record is
		// ignored.
		memory.Panes, memory.PaneLayout, memory.ActivePane = nil, nil, 0
	}
	if !validSettingsPages(memory) {
		memory.Settings, memory.SettingsScope = nil, ""
	}
	if changed {
		raw, err := json.Marshal(memory)
		if err != nil {
			return memory, err
		}
		if err := s.client.SaveViewMemory(ctx, s.attachment, s.workspaceID, raw); err != nil {
			return memory, err
		}
	}
	return memory, nil
}

// Save publishes only a newer version of the already captured view record. It
// tells the core what the user opened and closed, and keeps the rest for this
// terminal. ErrNotReported means that only the report is missing.
func (s *Store) Save(version uint64, raw []byte, shown Shown) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if version <= s.written {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), viewMemoryIOTimeout)
	defer cancel()
	if err := s.client.SaveViewMemory(ctx, s.attachment, s.workspaceID, raw); err != nil {
		return err
	}
	if err := s.report(raw, shown); err != nil {
		return errors.Join(ErrNotReported, err)
	}
	s.written = version
	return nil
}

func (s *Store) report(raw []byte, shown Shown) error {
	if s.shared == nil {
		return nil
	}
	var view Memory
	if err := json.Unmarshal(raw, &view); err != nil {
		return err
	}
	if !s.ready {
		// The first read failed. Learn what the core has before the first
		// report, so it holds only what this window adds.
		if _, err := s.restore(Memory{}); err != nil {
			return err
		}
	}
	change, next := s.work.Report(view, shown)
	if !change.Empty() {
		ctx, cancel := context.WithTimeout(context.Background(), sharedTimeout)
		defer cancel()
		if err := s.shared.ReportOpenWork(ctx, change); err != nil {
			return err
		}
	}
	s.work = next
	return nil
}

// Saved pane work is deliberately bounded: a corrupt or hand-edited profile
// must not make the shell build an unbounded layout or open an unbounded list
// of documents.
const (
	MaxPanes        = 16
	MaxFilesPerPane = 64
	MaxPaneDepth    = 12
	MaxPathBytes    = 4096
)

// ValidPanes accepts only a complete tree that names every remembered pane
// exactly once. A partial record would restore a layout with a lost pane.
func ValidPanes(memory Memory) bool {
	if len(memory.Panes) == 0 {
		return memory.PaneLayout == nil
	}
	if len(memory.Panes) > MaxPanes || memory.PaneLayout == nil {
		return false
	}
	seen := make([]bool, len(memory.Panes))
	totalFiles := 0
	for _, pane := range memory.Panes {
		if len(pane.Files) > MaxFilesPerPane {
			return false
		}
		if len(pane.PDF) > len(pane.Files) {
			return false
		}
		for path, p := range pane.PDF {
			if !slices.Contains(pane.Files, path) || !p.Valid() {
				return false
			}
		}
		if len(pane.Places) > len(pane.Files) {
			return false
		}
		for path, p := range pane.Places {
			if !slices.Contains(pane.Files, path) || p.Version == "" || len(p.Version) > 128 || len(p.Prefix) > 64 || p.Length < 0 || p.Top < 0 || p.Caret < 0 {
				return false
			}
		}
		if len(pane.Indentation) > len(pane.Files) {
			return false
		}
		for path, c := range pane.Indentation {
			if !slices.Contains(pane.Files, path) || c.Validate() != nil {
				return false
			}
		}
		if len(pane.Folds) > len(pane.Files) {
			return false
		}
		for path, folds := range pane.Folds {
			if !slices.Contains(pane.Files, path) || folds == nil || len(folds.Ranges) > syntax.MaxStructure {
				return false
			}
		}
		totalFiles += len(pane.Files)
		if totalFiles > MaxPanes*MaxFilesPerPane {
			return false
		}
		for _, path := range append(append([]string(nil), pane.Files...), pane.Active) {
			if len(path) > MaxPathBytes {
				return false
			}
		}
	}
	var visit func(*PaneNode, int) bool
	visit = func(node *PaneNode, depth int) bool {
		if node == nil || depth > MaxPaneDepth {
			return false
		}
		if !node.Split {
			if node.Leaf < 0 || node.Leaf >= len(memory.Panes) || seen[node.Leaf] {
				return false
			}
			seen[node.Leaf] = true
			return true
		}
		if node.Direction != "row" && node.Direction != "column" {
			return false
		}
		if node.Fraction < 0 || node.Fraction > 1 {
			return false
		}
		return visit(node.First, depth+1) && visit(node.Second, depth+1)
	}
	if !visit(memory.PaneLayout, 0) {
		return false
	}
	for _, ok := range seen {
		if !ok {
			return false
		}
	}
	return true
}
