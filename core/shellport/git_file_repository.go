package shellport

import "context"

// GitFileRepository resolves Git ownership independently of panel selection.
type GitFileRepository interface {
	GitRepositoryForPath(ctx context.Context, path string) (string, error)
}
