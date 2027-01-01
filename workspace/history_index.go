package workspace

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"crude/agent/harness"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessionimport"
	"crude/types/setting"
)

// SetHistoryIndex binds the application index before workspace publication.
func (w *Workspace) SetHistoryIndex(index *sessionimport.Index) { w.historyIndex = index }

// HistoryDiscovery captures a single request's settings before it leaves the
// owner. Startup and attached shells share the index, but never a scope.
type HistoryDiscovery struct {
	index    *sessionimport.Index
	settings setting.History
	accounts map[string]provider.Account
	dir      string
}

// StartupHistory uses only the application settings, before attachment.
func StartupHistory(index *sessionimport.Index, app setting.App) HistoryDiscovery {
	return HistoryDiscovery{index: index, settings: app.History.Clone(), accounts: app.Accounts}
}

// HistoryDiscovery captures this workspace's current scope without disk I/O.
func (w *Workspace) HistoryDiscovery() HistoryDiscovery {
	h := HistoryDiscovery{index: w.historyIndex, settings: w.appDefaults.History.WithOverrides(w.LoadWorkspaceOverrides().History), dir: filepath.Join(w.WorkspaceDir, "sessions")}
	if h.settings.EnabledValue() {
		h.accounts = w.AllAccounts()
	}
	return h
}

func (h HistoryDiscovery) catalog(inspect bool) *sessionimport.Catalog {
	if !h.settings.EnabledValue() {
		return &sessionimport.Catalog{}
	}
	c := sessionimport.NewCatalog(sessionimport.HostEnvironment())
	c.Sources = slices.DeleteFunc(c.Sources, func(s sessionimport.Source) bool { return slices.Contains(h.settings.HiddenSources, s.ID) })
	c.ExtraRoots = map[string][]string{}
	for _, folder := range h.settings.Folders {
		if filepath.IsAbs(folder.Path) && !strings.ContainsAny(folder.Path, "\r\n\x00") {
			c.ExtraRoots[folder.Source] = append(c.ExtraRoots[folder.Source], filepath.Clean(folder.Path))
		}
	}
	c.Accounts = programHomes(c, h.accounts, inspect)
	return c
}

// Read-only shells and embedded workspaces can exist before an index is
// attached. Never construct a catalog or scan the host on their behalf.
var errHistoryUnavailable = errors.New("chat history is not available. Reopen the workspace and try again")

// Refresh scans only the enabled roots, leaving the shared cache alone when off.
func (h HistoryDiscovery) Refresh(ctx context.Context) (sessionimport.RefreshResult, error) {
	if !h.settings.EnabledValue() {
		return sessionimport.RefreshResult{}, ctx.Err()
	}
	if h.index == nil {
		return sessionimport.RefreshResult{}, errHistoryUnavailable
	}
	return h.index.Refresh(ctx, h.catalog(true))
}

// Browse marks only this workspace's imports after filtering the cache.
func (h HistoryDiscovery) Browse(ctx context.Context, q sessionimport.Query) (sessionimport.IndexPage, error) {
	if !h.settings.EnabledValue() {
		return sessionimport.IndexPage{}, ctx.Err()
	}
	if h.index == nil {
		return sessionimport.IndexPage{}, errHistoryUnavailable
	}
	page, err := h.index.BrowseFor(ctx, h.catalog(false), q)
	if err == nil && h.dir != "" && len(page.Entries) > 0 {
		session.MarkImportedHistory(h.dir, page.Entries)
		page.Entries = session.WithoutOwnHistory(h.dir, page.Entries)
	}
	return page, err
}

// Folders groups only sessions the current scope can see. It says which folders
// this computer does not have any more.
func (h HistoryDiscovery) Folders(ctx context.Context, q sessionimport.Query) (sessionimport.FolderPage, error) {
	if !h.settings.EnabledValue() {
		return sessionimport.FolderPage{}, ctx.Err()
	}
	if h.index == nil {
		return sessionimport.FolderPage{}, errHistoryUnavailable
	}
	page, err := h.index.FoldersFor(ctx, h.catalog(false), q)
	for i, folder := range page.Folders {
		info, err := os.Stat(folder.Path)
		page.Folders[i].Missing = err != nil || !info.IsDir()
	}
	return page, err
}

func programHomes(c *sessionimport.Catalog, accounts map[string]provider.Account, inspect bool) []sessionimport.AccountHome {
	var homes []sessionimport.AccountHome
	for _, id := range slices.Sorted(maps.Keys(accounts)) {
		a := accounts[id]
		if a.Connection.APIStandard != provider.AgentProtocolID {
			continue
		}
		addr, err := provider.ParseAgentAddress(a.Connection.ProviderURL)
		if err != nil {
			continue
		}
		for _, home := range harness.ProgramHomes(c, id, addr) {
			if inspect {
				home.Program.Installed = harness.Default().Installer.Installation(addr)
			}
			homes = append(homes, home)
		}
	}
	return homes
}
