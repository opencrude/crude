package viewmodel

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitdiff"
	"crude/tui/screens/gitpanel"
	"crude/types/usertext"
	"crude/workspace/gitrepo"
)

const (
	// gitChangesBudget bounds the comparison bytes kept for the change list.
	// Prefetch stops below it; files out of view leave first when it is full.
	gitChangesBudget = 64 << 20
	// gitChangesBatchTarget is the time one background batch should take, so
	// a click on another file waits for at most one short batch.
	gitChangesBatchTarget = 150 * time.Millisecond
	gitChangesBatchMax    = 64
	// gitChangesVisibleMax bounds a batch of files in view: the selection and
	// a screen of rows load together, before any background work.
	gitChangesVisibleMax = 24
	gitChangesRetry      = 2 * time.Second
	// Reviews receive their own copy of the list. Above this many files a
	// background batch republishes them at most every gitChangesReviewEvery;
	// a batch of files in view republishes at once.
	gitChangesReviewCopy  = 2000
	gitChangesReviewEvery = 500 * time.Millisecond
)

// gitChangesLoader prepares the Changes panel's comparisons progressively:
// first the selected file and the rows and review files in view, then the
// rest of the list in display order. One batch runs at a time; requests made
// meanwhile only change what the next batch picks. A prepared file is kept
// while its change's Revision is unchanged, so a refresh after one edit
// reloads one file. A batch nobody needs any more is cancelled.
type gitChangesLoader struct {
	root       string
	source     string
	sequence   uint64
	order      []gitrepo.Change // the panel's changes in display order
	index      map[string]int   // change key to position in order
	entries    map[string]*gitChangeEntry
	cursor     int // next background candidate in order
	batch      *gitChangesBatch
	generation uint64
	size       int // adaptive background batch size
	retained   int
	pass       uint64
	failure    error
	retryAt    time.Time
	// files is aligned with order: the prepared file, or a placeholder while
	// it loads. A batch updates its positions in place, so publishing costs
	// the batch, not the list. The panel reads it through index; reviews get
	// copies.
	files         []gitdiff.File
	dirty         bool // the panel has not seen files
	reviewsDirty  bool // following reviews have not seen files
	reviewsUrgent bool // a file in view changed since they last saw it
	reviewsAt     time.Time
	view          []string // reused key buffer for gitChangesInView
}

type gitChangeEntry struct {
	file gitdiff.File // file.Change is the exact change, Revision included
	seen uint64       // last pass that found it in view
}

type gitChangesBatch struct {
	generation uint64
	changes    []gitrepo.Change
	visible    bool
	cancel     context.CancelFunc
}

// gitChangesLoadedMsg carries one prepared batch.
type gitChangesLoadedMsg struct {
	workspace, generation uint64
	widthGen              uint64
	root                  string
	files                 []gitdiff.File
	elapsed               time.Duration
	err                   error
}

func (l *gitChangesLoader) reset(root string) {
	l.cancelBatch()
	*l = gitChangesLoader{root: root, generation: l.generation, dirty: true, reviewsDirty: true, reviewsUrgent: true}
}

func (l *gitChangesLoader) cancelBatch() {
	if l.batch != nil {
		l.batch.cancel()
		l.batch = nil
	}
}

// sync keeps only comparisons of unchanged revisions. A pending replacement
// must not offer actions on old bytes, even if the new comparison fails.
func (l *gitChangesLoader) sync(snapshot gitrepo.Snapshot) {
	l.source, l.sequence = snapshot.SourceID, snapshot.Sequence
	if slices.Equal(l.order, snapshot.Changes) {
		return
	}
	l.order = slices.Clone(snapshot.Changes)
	l.index = make(map[string]int, len(l.order))
	for position, change := range l.order {
		l.index[gitdiff.ChangeKey(change)] = position
	}
	for key, entry := range l.entries {
		if !l.current(key) {
			l.retained -= entry.file.Bytes()
			delete(l.entries, key)
		}
	}
	l.files = make([]gitdiff.File, len(l.order))
	for position, change := range l.order {
		if entry := l.entries[gitdiff.ChangeKey(change)]; entry != nil {
			l.files[position] = entry.file
		} else {
			l.files[position] = gitdiff.PendingFile(change)
		}
	}
	l.cursor, l.dirty, l.reviewsDirty, l.reviewsUrgent = 0, true, true, true
	l.failure, l.retryAt = nil, time.Time{}
}

// fail shows the reason on every file still loading.
func (l *gitChangesLoader) fail(err error) {
	l.failure, l.dirty, l.reviewsDirty, l.reviewsUrgent = err, true, true, true
	note := usertext.Join("Could not read the file changes", usertext.Reason(err), "Press Ctrl+R to refresh")
	for position := range l.files {
		if l.files[position].Pending() {
			l.files[position].Note = note
		}
	}
}

func (l *gitChangesLoader) current(key string) bool {
	entry := l.entries[key]
	position, listed := l.index[key]
	return entry != nil && listed && entry.file.Change == l.order[position]
}

// wanted reports whether a running batch still prepares a listed revision.
func (l *gitChangesLoader) wanted(batch *gitChangesBatch) bool {
	for _, change := range batch.changes {
		key := gitdiff.ChangeKey(change)
		if position, listed := l.index[key]; listed && l.order[position] == change {
			return true
		}
	}
	return false
}

// pick chooses the next batch: the selected file alone when it is missing,
// so the preview appears first; then missing or outdated files in view; then
// background files in display order while the budget allows. inView lists the
// selection first when there is one.
func (l *gitChangesLoader) pick(inView []string, selected bool) ([]gitrepo.Change, bool) {
	l.pass++
	if selected && len(inView) > 0 && !l.current(inView[0]) {
		if position, listed := l.index[inView[0]]; listed {
			return []gitrepo.Change{l.order[position]}, true
		}
	}
	var picked []gitrepo.Change
	for _, key := range inView {
		position, listed := l.index[key]
		if !listed {
			continue
		}
		if entry := l.entries[key]; entry != nil {
			entry.seen = l.pass
		}
		if !l.current(key) && len(picked) < gitChangesVisibleMax && !slices.Contains(picked, l.order[position]) {
			picked = append(picked, l.order[position])
		}
	}
	if len(picked) > 0 {
		return picked, true
	}
	if l.size == 0 {
		l.size = 4
	}
	// Advance only past completed work. If the read fails or is cancelled,
	// resume at its first missing file without rescanning the entire list.
	for i := l.cursor; i < len(l.order) && len(picked) < l.size && l.retained < gitChangesBudget*3/4; i++ {
		change := l.order[i]
		if !l.current(gitdiff.ChangeKey(change)) {
			picked = append(picked, change)
		} else if len(picked) == 0 {
			l.cursor = i + 1
		}
	}
	return picked, false
}

// apply keeps each prepared file whose change is still listed with the same
// revision, adapts the batch size to the measured time and evicts files out
// of view above the budget.
func (l *gitChangesLoader) apply(batch *gitChangesBatch, files []gitdiff.File, elapsed time.Duration) {
	if !batch.visible && len(batch.changes) >= l.size {
		switch {
		case elapsed < gitChangesBatchTarget/2:
			l.size = min(gitChangesBatchMax, l.size*2)
		case elapsed > 2*gitChangesBatchTarget:
			l.size = max(1, l.size/2)
		}
	}
	if l.entries == nil {
		l.entries = make(map[string]*gitChangeEntry)
	}
	for _, file := range files {
		position, listed := l.index[file.Key]
		if !listed || l.order[position] != file.Change {
			continue // the change moved on while the batch ran
		}
		if old := l.entries[file.Key]; old != nil {
			l.retained -= old.file.Bytes()
		}
		l.entries[file.Key] = &gitChangeEntry{file: file, seen: l.pass}
		l.retained += file.Bytes()
		l.files[position] = file
	}
	if l.failure != nil {
		// The repository reads again: files still loading say so again.
		for position := range l.files {
			if l.files[position].Pending() {
				l.files[position] = gitdiff.PendingFile(l.order[position])
			}
		}
	}
	l.failure, l.dirty, l.reviewsDirty = nil, true, true
	l.reviewsUrgent = l.reviewsUrgent || batch.visible
	l.evict()
}

func (l *gitChangesLoader) evict() {
	if l.retained <= gitChangesBudget {
		return
	}
	keys := make([]string, 0, len(l.entries))
	for key, entry := range l.entries {
		if entry.seen < l.pass {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, func(a, b string) int { return cmp.Compare(l.entries[a].seen, l.entries[b].seen) })
	for _, key := range keys {
		if l.retained <= gitChangesBudget*3/4 {
			break
		}
		l.retained -= l.entries[key].file.Bytes()
		delete(l.entries, key)
		position := l.index[key]
		l.files[position] = gitdiff.PendingFile(l.order[position])
	}
	// Evicted files load again when they come into view. Background prefetch
	// has filled the budget: it stops until the list changes, so it never
	// reloads what it just evicted.
	l.cursor = len(l.order)
}

// gitChangesShown reports whether any surface shows the panel's comparisons:
// the Changes preview or a review that follows the panel.
func (m *App) gitChangesShown() bool {
	if m.git.panel == nil {
		return false
	}
	if m.gitPanelOpen() && m.git.panel.Mode() == gitpanel.ModeChanges && !m.git.panel.AllRepositoryChanges() {
		return true
	}
	return m.gitChangeReviewOpen()
}

// gitChangesInView lists change keys in priority order: the selected file,
// the files on screen in reviews, then the rows on screen in the list.
// selected reports that the first key is the panel's selection.
func (m *App) gitChangesInView() (keys []string, selected bool) {
	keys = m.git.changes.view[:0]
	defer func() { m.git.changes.view = keys[:0] }()
	panel := m.gitPanelOpen() && m.git.panel.Mode() == gitpanel.ModeChanges && !m.git.panel.AllRepositoryChanges()
	if panel {
		if change, ok := m.git.panel.SelectedChange(); ok {
			keys, selected = append(keys, gitdiff.ChangeKey(change)), true
		}
	}
	for _, view := range m.git.reviews {
		if m.git.reviewFollowsPanel(view) && m.Win != nil && m.Win.IndexOf(view.tab) >= 0 {
			keys = view.screen.Document().AppendVisibleKeys(keys, 0)
		}
	}
	if panel {
		keys = m.git.panel.AppendVisibleChangeKeys(keys)
	}
	return keys, selected
}

// drainGitChanges runs after every update. It costs O(rows in view) unless a
// new snapshot arrived, starts at most one batch and publishes once per
// change.
func (m *App) drainGitChanges() tea.Cmd {
	l := &m.git.changes
	if m.git.panel == nil {
		return nil
	}
	if !m.gitChangesShown() {
		// Nobody shows the comparisons: stop loading, keep what is prepared.
		l.cancelBatch()
		return nil
	}
	snapshot := m.git.panel.Snapshot()
	if snapshot.RepositoryRoot != l.root {
		l.reset(snapshot.RepositoryRoot)
	}
	if snapshot.SourceID != l.source || snapshot.Sequence != l.sequence {
		l.sync(snapshot)
	}
	var cmd tea.Cmd
	if l.batch != nil && !l.wanted(l.batch) {
		l.cancelBatch()
	}
	// An explicit refresh or mutation owns the repository lane; derived
	// comparisons wait for its status read instead of competing with it.
	if l.batch == nil && m.git.readsInFlight == 0 && !time.Now().Before(l.retryAt) {
		if picked, visible := l.pick(m.gitChangesInView()); len(picked) > 0 {
			cmd = m.startGitChangesBatch(picked, visible)
		}
	}
	if l.dirty {
		l.dirty = false
		m.git.panel.SetPreparedIndex(l.files, l.index)
	}
	// Reviews hold their own copy: an in-place batch update must not change
	// a document's files behind its row index.
	if l.reviewsDirty && (l.reviewsUrgent || len(l.files) <= gitChangesReviewCopy || time.Since(l.reviewsAt) >= gitChangesReviewEvery) {
		l.reviewsDirty, l.reviewsUrgent, l.reviewsAt = false, false, time.Now()
		if m.gitChangeReviewOpen() {
			m.showPreparedGitChanges(slices.Clone(l.files), snapshot.Branch)
		}
	}
	return cmd
}

func (m *App) startGitChangesBatch(changes []gitrepo.Change, visible bool) tea.Cmd {
	l := &m.git.changes
	m.ws.EnsureGit()
	service := m.gitPanelService()
	if service == nil {
		return nil
	}
	l.generation++
	ctx, cancel := m.git.sourceControlContext()
	l.batch = &gitChangesBatch{generation: l.generation, changes: changes, visible: visible, cancel: cancel}
	msg := gitChangesLoadedMsg{workspace: m.workspaces.switchGen.Load(), generation: l.generation, widthGen: m.comparison.widthGen, root: l.root}
	return m.comparison.command(cancel, func() tea.Msg {
		defer cancel()
		started := time.Now()
		items, err := service.CompareChanges(ctx, changes)
		if err == nil {
			msg.files, err = gitdiff.PrepareChangesContext(ctx, items)
		}
		msg.elapsed, msg.err = time.Since(started), err
		return msg
	})
}

func (m *App) applyGitChangesLoaded(msg gitChangesLoadedMsg) tea.Cmd {
	l := &m.git.changes
	if msg.workspace != m.workspaces.switchGen.Load() || l.batch == nil || msg.generation != l.batch.generation || msg.root != l.root {
		return nil
	}
	batch := l.batch
	l.batch = nil
	if msg.err != nil {
		if errors.Is(msg.err, context.Canceled) {
			return nil
		}
		// Show the reason on the files still loading and try again shortly,
		// or at once when the next snapshot arrives.
		l.fail(msg.err)
		l.retryAt = time.Now().Add(gitChangesRetry)
		if m.ws.Logger() != nil {
			m.ws.Logger().Debug("GIT", "prepare_changes_failed", "error", msg.err.Error())
		}
		return nil
	}
	l.apply(batch, msg.files, msg.elapsed)
	if msg.widthGen != m.comparison.widthGen {
		m.comparison.reflow = true
	}
	m.forceFrame()
	return nil
}

// cancelChangesPreparation stops the running batch. An explicit action must
// not queue behind a comparison of the state it is replacing; prepared files
// stay and reload only where their revision changes.
func (g *gitFeature) cancelChangesPreparation() { g.changes.cancelBatch() }

func (g *gitFeature) cancelPreparation() {
	g.cancelChangesPreparation()
	for _, cancel := range g.evidenceCancel {
		cancel()
	}
	clear(g.evidenceCancel)
}

// drainGitSyntax lexes the files in view in every Git comparison document,
// one job at a time. Files nobody looks at are never lexed.
func (m *App) drainGitSyntax() tea.Cmd {
	if m.git.syntaxBusy || m.asyncIOStopped.Load() {
		return nil
	}
	var jobs []gitdiff.SyntaxJob
	for _, document := range m.gitComparisonDocuments() {
		jobs = append(jobs, document.SyntaxJobs(8-len(jobs))...)
		if len(jobs) >= 8 {
			break
		}
	}
	if len(jobs) == 0 {
		return nil
	}
	m.git.syntaxBusy = true
	ctx, cancel := m.git.sourceControlContext()
	workspace := m.workspaces.switchGen.Load()
	return m.comparison.command(cancel, func() tea.Msg {
		defer cancel()
		return gitSyntaxMsg{workspace: workspace, results: gitdiff.Highlight(ctx, jobs)}
	})
}

type gitSyntaxMsg struct {
	workspace uint64
	results   []gitdiff.SyntaxResult
}

func (m *App) applyGitSyntax(msg gitSyntaxMsg) {
	m.git.syntaxBusy = false
	// Results always release their files, even from an older workspace: the
	// slots belong to documents that may still be shown.
	for _, result := range msg.results {
		result.Apply()
	}
	if msg.workspace == m.workspaces.switchGen.Load() {
		if m.windowManager != nil && len(m.windowDiffDocuments()) > 0 {
			for _, fw := range m.windowManager.Windows() {
				fw.MarkContentDirty()
			}
		}
		m.forceFrame()
	}
}

// gitComparisonDocuments lists the Git diff documents that can be on screen,
// the focused ones first.
func (m *App) gitComparisonDocuments() []*gitdiff.Document {
	var documents []*gitdiff.Document
	if m.gitPanelOpen() {
		documents = append(documents, m.git.panel.ComparisonDocuments()...)
	}
	for _, view := range m.git.reviews {
		if m.Win != nil && m.Win.IndexOf(view.tab) >= 0 {
			documents = append(documents, view.screen.Document())
		}
	}
	if m.history.panel != nil {
		documents = append(documents, m.history.panel.PreviewDocument())
	}
	return append(documents, m.windowDiffDocuments()...)
}
