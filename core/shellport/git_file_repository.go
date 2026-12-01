package shellport

import "context"

// GitFileRepository resolves Git ownership independently of panel selection.
type GitFileRepository interface {
	FileLFS(ctx context.Context, path string) (string, bool, error)
	GitRepositoryForPath(ctx context.Context, path string) (string, error)
}
