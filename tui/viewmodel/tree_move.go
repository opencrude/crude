package viewmodel

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/shelltree"
	"crude/tui/ui"
	"crude/workspace/fileops"
	"crude/workspace/pathbrowse"
)

// treeNames uses the same host as the tree loader. Never inspect a connected
// workspace on the shell's disk, or infer absence from a collapsed folder.
func treeNames(ctx context.Context, owner shellport.Workspace, dir string) (map[string]bool, error) {
	names := map[string]bool{}
	if files, ok := owner.(shellport.ClientFiles); ok {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		entries, err := files.BrowseDirectory(ctx, dir)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			names[treeNameKey(dir, entry.Name)] = true
		}
	} else {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			names[treeNameKey(dir, entry.Name())] = true
		}
	}
	return names, ctx.Err()
}

func treeNameKey(dir, name string) string {
	if pathbrowse.WindowsVolume(dir) != "" {
		return strings.ToLower(name)
	}
	return name
}

type treeRelocation struct {
	from, to string
	folder   bool
}

// A move owns one immutable list for confirmation and one undo record made
// from the successful renames. A retry never replays successful entries.
type treeMove struct {
	owner      shellport.Workspace
	generation uint64
	entries    []treeRelocation
	stayed     map[string]bool
	cut        *treeClipboard
	undo       bool
}

func (move *treeMove) current(m *App) bool {
	return move != nil && move.owner == m.ws && move.generation == m.workspaces.switchGen.Load() && !m.asyncIOStopped.Load()
}

type treeMovePreview struct {
	request *treeMove
	names   map[string]bool
	err     error
}
type treeMoveResult struct {
	request *treeMove
	results []fileops.ResultMsg
}

func (m *App) proposeTreeMove(drop shelltree.TreeDrop) tea.Cmd {
	if m.tree.moving.current(m) {
		return nil
	}
	request := &treeMove{owner: m.ws, generation: m.workspaces.switchGen.Load(), stayed: map[string]bool{}}
	for _, source := range drop.MoveEntries() {
		if !shelltree.ValidMoveTarget(source.Path, drop.TargetDir) {
			request.stayed[source.Path] = true
			continue
		}
		request.entries = append(request.entries, treeRelocation{source.Path, filepath.Join(drop.TargetDir, filepath.Base(source.Path)), source.IsDir})
	}
	if len(request.entries) == 0 {
		return nil
	}
	m.tree.movePending = request
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		names, err := treeNames(ctx, request.owner, drop.TargetDir)
		return treeMovePreview{request, names, err}
	})
}

// treeMoveNames is the most names that the question lists.
const treeMoveNames = 6

func treeGroupLabel(entries []treeRelocation) string {
	unit := "files"
	for _, e := range entries {
		if e.folder {
			unit = "items"
			break
		}
	}
	return fmt.Sprintf("%d %s", len(entries), unit)
}

// partitionMove reserves equal destination names in tree order. Report each
// conflict before presenting the exact subset the Move button will commit.
func (m *App) partitionMove(move *treeMove, names map[string]bool, dir string) []string {
	counts := map[string]int{}
	var occupied []string
	var ready []treeRelocation
	for _, e := range move.entries {
		name := filepath.Base(e.from)
		key := treeNameKey(dir, name)
		if names[key] {
			occupied = append(occupied, name)
		} else {
			counts[key]++
			if counts[key] == 1 {
				ready = append(ready, e)
				continue
			}
		}
		move.stayed[e.from] = true
	}
	var lines []string
	if len(occupied) == 1 {
		lines = append(lines, fmt.Sprintf("%s is already in %s and stays here.", occupied[0], m.treeRel(dir)))
	} else if n := len(occupied); n > 1 {
		if n > treeMoveNames {
			occupied = append(occupied[:treeMoveNames:treeMoveNames], fmt.Sprintf("and %d more", n-treeMoveNames))
		}
		lines = append(lines, fmt.Sprintf("%d files are already in %s and stay here: %s", n, m.treeRel(dir), strings.Join(occupied, ", ")))
	}
	duplicates := 0
	for _, e := range ready {
		name := filepath.Base(e.from)
		n := counts[treeNameKey(dir, name)]
		if n <= 1 {
			continue
		}
		duplicates++
		if duplicates > 3 {
			lines = append(lines, "and more")
			break
		}
		lines = append(lines, fmt.Sprintf("%d files have the name %s. Only %s moves.", n, name, m.treeRel(e.from)))
	}
	move.entries = ready
	return lines
}

func (m *App) confirmTreeMove(msg treeMovePreview) {
	move := msg.request
	if !move.current(m) || move != m.tree.movePending {
		return
	}
	if msg.err != nil {
		m.tree.movePending = nil
		m.Feedback.NotifyFailure("Could not move "+filepath.Base(move.entries[0].from), msg.err)
		return
	}
	dir := filepath.Dir(move.entries[0].to)
	to := m.treeRel(dir)
	lines := m.partitionMove(move, msg.names, dir)
	buttons := []ui.ConfirmButtonSpec{{Label: "Move", ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionNo}}
	question := "Nothing to move"
	switch len(move.entries) {
	case 0:
		buttons = []ui.ConfirmButtonSpec{{Label: "Close", ActionID: ui.ConfirmActionNo}}
	case 1:
		e := move.entries[0]
		question = fmt.Sprintf("Move %s to %s?", filepath.Base(e.from), to)
		lines = append(lines, "From "+m.treeRel(e.from), "To "+m.treeRel(e.to), "Press Ctrl+Z in the file tree to move it back.")
	default:
		question = fmt.Sprintf("Move %s to %s?", treeGroupLabel(move.entries), to)
		for i, e := range move.entries {
			if i == treeMoveNames {
				lines = append(lines, fmt.Sprintf("and %d more", len(move.entries)-i))
				break
			}
			lines = append(lines, filepath.Base(e.from))
		}
		lines = append(lines, "", "Press Ctrl+Z in the file tree to move them back.")
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: "Move", Question: question, Detail: strings.Join(lines, "\n"), Buttons: buttons, Width: 64, FocusedIndex: 0})
	m.openConfirmModal(overlayTreeMove, frame, m.activateTreeMove, func() {
		if m.tree.movePending == move {
			m.tree.movePending = nil
		}
	})
}

func (m *App) activateTreeMove(choice int) tea.Cmd {
	move := m.tree.movePending
	m.overlayHost.Close(overlayTreeMove)
	if choice != 0 || !move.current(m) || len(move.entries) == 0 {
		return nil
	}
	return m.runTreeMove(move)
}

func (m *App) undoTreeMove() tea.Cmd {
	if !m.tree.lastMove.current(m) {
		m.Feedback.NotifyInfo("There is no move to undo.")
		return nil
	}
	return m.runTreeMove(m.tree.lastMove)
}

func (m *App) runTreeMove(move *treeMove) tea.Cmd {
	if m.tree.moving.current(m) || !move.current(m) {
		return nil
	}
	m.tree.moving = move
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		result := treeMoveResult{request: move}
		for _, e := range move.entries {
			if ctx.Err() != nil {
				return nil
			}
			result.results = append(result.results, move.owner.RenamePath(e.from, e.to))
		}
		return result
	})
}

func (m *App) applyTreeMove(msg treeMoveResult) tea.Cmd {
	move := msg.request
	if !move.current(m) || move != m.tree.moving {
		return nil
	}
	m.tree.moving = nil
	undo := &treeMove{owner: move.owner, generation: move.generation, undo: true}
	var cmds []tea.Cmd
	var failures []string
	var first string
	for i, r := range msg.results {
		e := move.entries[i]
		cmds = append(cmds, m.readTreeAround(r, []string{e.from, e.to}))
		if r.Err != nil {
			if move.undo {
				undo.entries = append(undo.entries, e)
			} else if move.stayed != nil {
				move.stayed[e.from] = true
			}
			what := "Could not move " + filepath.Base(e.from)
			if move.undo {
				what += " back"
			}
			if len(msg.results) == 1 {
				m.Feedback.NotifyFailure(what, r.Err)
			} else {
				failures = append(failures, what+": "+strings.TrimSuffix(r.Err.Error(), ".")+".")
			}
			continue
		}
		if err := m.followRelocation(e.from, e.to); err != nil {
			m.Feedback.NotifyFailure("Could not open "+filepath.Base(e.to), err)
		}
		if first == "" {
			first = e.to
		}
		if !move.undo {
			undo.entries = append(undo.entries, treeRelocation{e.to, e.from, e.folder})
		}
		if clip := m.tree.clip; clip != nil && clip.cut && clip.path == e.from && (move.cut == nil || move.cut == clip) {
			m.tree.clip = nil
		}
	}
	if move.undo || first != "" {
		m.tree.lastMove = nil
		if len(undo.entries) > 0 {
			m.tree.lastMove = undo
		}
	}
	if move.stayed != nil {
		m.tree.screen.KeepChecks(move.stayed)
		m.rootHost.MarkLayout()
	}
	if first != "" {
		m.Tree.Model.Select(first)
		cmds = append(cmds, m.showInTree(first))
	}
	switch {
	case len(failures) > 0:
		dest := "back"
		if !move.undo {
			dest = "to " + m.treeRel(filepath.Dir(move.entries[0].to))
		}
		m.Feedback.NotifyError(fmt.Sprintf("Moved %d of %s %s. %s", len(msg.results)-len(failures), treeGroupLabel(move.entries), dest, strings.Join(failures, " ")))
	case first != "":
		label := treeGroupLabel(move.entries)
		if len(move.entries) == 1 {
			label = filepath.Base(first)
		}
		if move.undo {
			if len(move.entries) == 1 {
				m.Feedback.NotifyInfo("Moved " + label + " back to " + m.treeRel(filepath.Dir(first)) + ".")
			} else {
				m.Feedback.NotifyInfo("Moved " + label + " back.")
			}
		} else {
			m.Feedback.NotifyInfo("Moved " + label + " to " + m.treeRel(filepath.Dir(first)) + ". Press Ctrl+Z in the file tree to undo.")
		}
	}
	return tea.Batch(cmds...)
}
