package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
)

var _ shellport.LargeFiles = (*Workspace)(nil)

// ReadFileRange reads one part of a file on the core host.
func (w *Workspace) ReadFileRange(ctx context.Context, in coreprotocol.FileRangeRequest) (coreprotocol.FileRange, error) {
	in.Path = w.CanonicalClientPath(in.Path)
	var out coreprotocol.FileRange
	err := w.call(ctx, coreprotocol.ClientFilesReadRange, &in, &out)
	return out, err
}

// SpliceFile saves a large file from its pieces on the core host.
func (w *Workspace) SpliceFile(ctx context.Context, in coreprotocol.FileSpliceRequest) (coreprotocol.FileSpliceResult, error) {
	in.Path = w.CanonicalClientPath(in.Path)
	var out coreprotocol.FileSpliceResult
	err := w.call(ctx, coreprotocol.ClientFilesSplice, &in, &out)
	return out, err
}
