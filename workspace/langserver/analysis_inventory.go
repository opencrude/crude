package langserver

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"

	"crude/insight/catalog"
	"crude/internal/fileuri"
	"crude/types/insight"
	"crude/types/setting"
)

// Assembly assigns each eligible file to the same root and launch as the editor.
// The listing is immutable until the next assembly. No root lookup or catalog
// resolution runs in the progress reader, on the editor lock, or per frame.
type analysisGroup struct {
	key, rootURI      string
	project           bool
	diagnosticOnWrite bool
	spec              setting.LSPServerSpec
	paths             []string
	diskPaths         []string
}

type analysisInventory struct {
	groups   []*analysisGroup
	byKey    map[string]*analysisGroup
	owners   map[string]string
	diskPull map[string]string // path to protocol language ID, for declared disk pulls
	// Counts are derived from current facts, not submissions or silence.
	counts  map[string]int
	version uint64
}

// sameOwnership reports an unchanged analysis inventory. A directory event
// can require listing again without changing any source ownership. It must
// not cancel checks already working against exactly that inventory.
func (inv *analysisInventory) sameOwnership(next *analysisInventory) bool {
	if inv == nil || !maps.Equal(inv.owners, next.owners) || !maps.Equal(inv.diskPull, next.diskPull) || len(inv.byKey) != len(next.byKey) {
		return false
	}
	for key, group := range inv.byKey {
		if candidate := next.byKey[key]; candidate == nil || group.project != candidate.project || group.diagnosticOnWrite != candidate.diagnosticOnWrite {
			return false
		}
	}
	return true
}

func planAnalysis(ctx context.Context, discovery *assemblyDiscovery, settings setting.LSP, plan insight.AssemblyPlan) *analysisInventory {
	inventory := &analysisInventory{owners: make(map[string]string), byKey: make(map[string]*analysisGroup)}
	settings.Enabled = true
	resolver := settings.PrepareResolver()
	servers := catalog.Current()
	for _, l := range plan.Languages {
		lang := discovery.languages[l.ID]
		if l.Status != insight.ToolReady || lang == nil || len(lang.paths) == 0 {
			continue
		}
		spec, ok := resolver.ResolveServer(lang.paths[0])
		if !ok {
			continue
		}
		if l.Source == insight.ToolSourceStore {
			spec.Command = l.Executable
		}
		spec.Executable = l.Executable
		server, _ := servers.Server(spec.ServerID)
		pullFromDisk := slices.Contains(server.DiagnosticDiskPull, l.ID)
		diskEligible := server.DiskPullFiles(runtime.GOOS, func(name string) string {
			if value, ok := spec.Environment[name]; ok {
				return value
			}
			return os.Getenv(name)
		}, spec.Settings)
		dirs := map[string]*analysisGroup{}
		roots := map[string]*analysisGroup{}
		for _, path := range lang.paths {
			if ctx.Err() != nil {
				return nil
			}
			rel, err := filepath.Rel(discovery.root, path)
			if err != nil || vendoredPath(filepath.ToSlash(rel)) {
				continue
			}
			dir := filepath.Dir(path)
			group := dirs[dir]
			if group == nil {
				uri := resolveLSPRoot(path, discovery.root, spec.RootMarkers, spec.WorkspaceRootMarkers)
				group = roots[uri]
				if group == nil {
					key := lspServerKey(uri, spec)
					group = inventory.byKey[key]
					if group == nil {
						group = &analysisGroup{key: key, rootURI: uri, spec: spec,
							project:           declaresProject(spec, uri) || spec.DiagnosticScope == catalog.ScopeWorkspacePull,
							diagnosticOnWrite: server.DiagnosticViewOnWrite}
						inventory.byKey[key] = group
						inventory.groups = append(inventory.groups, group)
					}
					roots[uri] = group
				}
				dirs[dir] = group
			}
			group.paths = append(group.paths, path)
			inventory.owners[path] = group.key
			if group.project && pullFromDisk && diskEligible(path) {
				if inventory.diskPull == nil {
					inventory.diskPull = make(map[string]string)
				}
				inventory.diskPull[path] = spec.LanguageID
				group.diskPaths = append(group.diskPaths, path)
			}
		}
	}
	sort.Slice(inventory.groups, func(i, j int) bool {
		a, b := inventory.groups[i], inventory.groups[j]
		if len(a.paths) != len(b.paths) {
			return len(a.paths) > len(b.paths)
		}
		return a.key < b.key
	})
	for _, g := range inventory.groups {
		slices.Sort(g.paths)
		slices.Sort(g.diskPaths)
	}
	return inventory
}

func (m *Manager) analysisProgressLocked() []insight.ServerAnalysis {
	inv := m.inventory
	if inv == nil || m.discovery == nil || !m.projectCheckAllowedLocked() || m.facts() == nil {
		return nil
	}
	store := m.facts()
	if inv.counts == nil || store.Version() != inv.version {
		inv.version, inv.counts = store.CountCurrent(inv.owners, func(b insight.Boundary) bool {
			g := inv.byKey[b.Context.ID]
			if m.forceFallback || len(g.diskPaths) == 0 {
				return true
			}
			return inv.diskPull[b.Source.Path] != "" && (!isProjectFact(b) || isCheckedFact(b))
		})
	}
	var rows []insight.ServerAnalysis
	for _, g := range inv.groups {
		state := m.states[g.key]
		supplement := m.supplementProjectLocked(g)
		if !supplement && m.nativeGroupLocked(g) {
			continue
		}
		total := len(g.paths)
		if supplement {
			total = len(g.diskPaths)
		}
		counts := m.checkCounts[g.key]
		total = max(0, total-counts.excluded)
		checked := inv.counts[g.key] + counts.clean
		// A queued, uninitialized server has not chosen its diagnostic model.
		// Do not label it as a fallback reporter before negotiation.
		failed := state != nil && state.status == insight.LSPFailed
		if !supplement && !failed && !m.forceFallback && counts.unchecked == 0 && m.checkWaits[g.key] == "" && (state == nil || state.status != insight.LSPConnected) {
			continue
		}
		if checked >= total || !failed && !supplement && !m.checkRunning && !m.checkPending && counts.unchecked == 0 {
			continue
		}
		root, _ := fileuri.ToPath(g.rootURI)
		row := insight.ServerAnalysis{ID: g.key, Server: filepath.Base(g.spec.Command), Root: root, Total: total, Checked: checked, Unchecked: counts.unchecked, Active: m.checkTargets[g.key] > 0}
		switch {
		case failed:
			row.Status = "Could not start"
			row.Active = false
		case state != nil && state.stopped:
			row.Status = "Stopped"
		case m.checkWaits[g.key] != "":
			row.Active = false
			row.Status = "Waiting " + m.checkWaits[g.key]
		case checked == 0 && counts.unchecked == 0:
			if row.Active {
				row.Status = "Checking files"
			} else {
				row.Status = insight.AnalysisWaiting
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// Supplement a native push provider only where the catalog documents a
// fuller disk report. Negotiated workspace pull takes precedence.
func (m *Manager) supplementProjectLocked(g *analysisGroup) bool {
	state := m.states[g.key]
	return len(g.diskPaths) > 0 && m.nativeGroupLocked(g) && !m.workspacePullLocked(state)
}

func (m *Manager) nativeGroupLocked(g *analysisGroup) bool {
	return m.reportsProjectLocked(g.key, m.states[g.key])
}

// declaresProject evaluates a catalog push declaration for this root. Some
// servers operate on single documents unless the root has a project marker.
// Assembly calls it off the state lock. A trailing slash requires a directory.
func declaresProject(spec setting.LSPServerSpec, uri string) bool {
	if spec.DiagnosticScope != insight.CoverageProject {
		return false
	}
	server, _ := catalog.Current().Server(spec.ServerID)
	if len(server.DiagnosticRootMarkers) == 0 {
		return true
	}
	root, err := fileuri.ToPath(uri)
	if err != nil {
		return false
	}
	for _, marker := range server.DiagnosticRootMarkers {
		name, dir := strings.CutSuffix(marker, "/")
		info, err := os.Stat(filepath.Join(root, name))
		if err == nil && (dir && info.IsDir() || !dir && info.Mode().IsRegular()) {
			return true
		}
	}
	return false
}

// Pick nearby files first, keeping files of one launch together to avoid
// evicting a server only to restart it for its next file.
func orderedFiles(paths, anchors []string) []string {
	type ranked struct {
		path        string
		rank, depth int
	}
	files := make([]ranked, 0, len(paths))
	for _, path := range paths {
		f := ranked{path: path, depth: strings.Count(filepath.ToSlash(path), "/")}
		for _, a := range anchors {
			f.rank = max(f.rank, sharedDirectories(a, filepath.Dir(path)))
		}
		files = append(files, f)
	}
	sort.SliceStable(files, func(i, j int) bool {
		if files[i].rank != files[j].rank {
			return files[i].rank > files[j].rank
		}
		return files[i].depth < files[j].depth
	})
	ordered := make([]string, len(files))
	for i, f := range files {
		ordered[i] = f.path
	}
	return ordered
}
