package shellport

import (
	"context"

	"crude/core/coreprotocol"
)

// LargeFiles reads and saves a file that is too large to open as a
// document. A read returns one part of the file; a save sends only the new
// text, and the core copies the rest from the file on disk.
type LargeFiles interface {
	ReadFileRange(context.Context, coreprotocol.FileRangeRequest) (coreprotocol.FileRange, error)
	SpliceFile(context.Context, coreprotocol.FileSpliceRequest) (coreprotocol.FileSpliceResult, error)
}
