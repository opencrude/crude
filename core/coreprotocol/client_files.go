package coreprotocol

import (
	"crude/workspace/folderkind"
	"time"
)

// Client file method names used by attached shells.
const (
	ClientFilesBrowse          = "client_files.browse"
	ClientFilesBrowseExternal  = "client_files.browse_external"
	ClientFilesResolve         = "client_files.resolve"
	ClientFilesCatalogExternal = "client_files.catalog_external"
	ClientFilesReadExternal    = "client_files.read_external"
)

// ClientCatalogRequest discovers only path metadata under an explicitly browsed folder.
type ClientCatalogRequest struct {
	Root          string `json:"root"`
	IncludeHidden bool   `json:"include_hidden"`
}

type ClientDirectoryEntry struct {
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	IsDir     bool      `json:"is_dir"`
	IsSymlink bool      `json:"is_symlink"`
	ModTime   time.Time `json:"mod_time"`
	// Size is a file's length in bytes; folders have none.
	Size int64 `json:"size,omitempty"`
}

// ExternalDirectory describes the selected core's directory and drive roots.
type ExternalDirectory struct {
	Entries []ClientDirectoryEntry `json:"entries"`
	Places  []folderkind.Place     `json:"places,omitempty"`
	Drives  []string               `json:"drives,omitempty"`
}
