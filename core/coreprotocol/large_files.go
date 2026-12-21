package coreprotocol

import "crude/text/fileindex"

// Ranged reads and spliced writes let the shell show and edit a file that is
// too large to hold as a document. The shell reads the parts it shows; a save
// sends only the edited text and the core copies the rest from the file on
// disk into the new file.
const (
	ClientFilesReadRange = "client_files.read_range"
	ClientFilesSplice    = "client_files.splice"
)

// MaxRangeRead bounds the bytes of one ranged read.
const MaxRangeRead = fileindex.PageSize

// MaxSpliceData bounds the new text of one spliced write.
const MaxSpliceData = 48 << 20

// MaxSplicePieces bounds the pieces of one spliced write.
const MaxSplicePieces = 1 << 16

// FileRangeRequest reads Limit bytes at Offset. A path outside the workspace
// needs External. Version, when set, must match the file's current version.
type FileRangeRequest struct {
	Search *fileindex.Search `json:"search,omitempty"`
	// Index requests a host scan instead of transferring bytes. It requires a pinned version and zero Limit.
	Index    *fileindex.Scanner `json:"index,omitempty"`
	Path     string             `json:"path"`
	External bool               `json:"external,omitempty"`
	Offset   int64              `json:"offset"`
	Limit    int                `json:"limit"`
	Version  string             `json:"version,omitempty"`
}

// FileRange is the bytes at Offset, the file's size and its version.
type FileRange struct {
	Match   int64            `json:"match,omitempty"` // absolute search hit, or -1 for no hit
	Index   *fileindex.Batch `json:"index,omitempty"`
	Path    string           `json:"path"`
	Offset  int64            `json:"offset"`
	Data    []byte           `json:"data"`
	Total   int64            `json:"total"`
	Version string           `json:"version"`
}

// FileSplicePiece is either Length bytes copied from Offset in the file on
// disk, or Data written as it is.
type FileSplicePiece struct {
	Offset int64  `json:"offset,omitempty"`
	Length int64  `json:"length,omitempty"`
	Data   []byte `json:"data,omitempty"`
}

// FileSpliceRequest replaces the file with its pieces, in order. The file on
// disk must still have Version.
type FileSpliceRequest struct {
	Path     string            `json:"path"`
	External bool              `json:"external,omitempty"`
	Version  string            `json:"version"`
	Pieces   []FileSplicePiece `json:"pieces"`
}

// FileSpliceResult is the new file's size and version.
type FileSpliceResult struct {
	Path    string `json:"path"`
	Total   int64  `json:"total"`
	Version string `json:"version"`
}

// FaultFileChanged reports a file that changed on disk after it was read.
const FaultFileChanged = "file_changed"
