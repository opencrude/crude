package pathbrowse

import (
	"context"

	"crude/third_party/fastwalk"
	"crude/workspace/fileio"
)

// Catalog is the path snapshot shared by the tree and file pickers. It contains metadata only.
type Catalog struct {
	Root      string
	Entries   []fastwalk.Entry
	Visited   int
	Skipped   int
	Errors    int
	Truncated bool
}

// Request controls one bounded recursive name/path discovery.
type Request struct {
	Root            string
	DirectoriesOnly bool
	IncludeHidden   bool
	MaxDepth        int
	MaxEntries      int
	MaxPathBytes    int64
}

// Scan discovers paths for picker and file-tree filtering. It is
// intentionally separate from the agent grep/glob tools and never reads file
// contents.
func Scan(ctx context.Context, req Request) (Catalog, error) {
	cat, err := fastwalk.Scan(ctx, fastwalk.Request{
		Root:            req.Root,
		DirectoriesOnly: req.DirectoriesOnly,
		IncludeHidden:   req.IncludeHidden,
		MaxDepth:        req.MaxDepth,
		MaxWorkers:      fastwalk.DefaultWorkers,
		MaxEntries:      req.MaxEntries,
		MaxPathBytes:    req.MaxPathBytes,
		SkipDir:         fileio.SkipDependencyDir,
	})
	return Catalog{
		Root: req.Root, Entries: cat.Entries, Visited: cat.Visited, Skipped: cat.Skipped,
		Errors: cat.Errors, Truncated: cat.Truncated,
	}, err
}
