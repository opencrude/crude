package gitservice

import (
	"context"
	"errors"

	"crude/workspace/gitrepo"
)

// ErrCheckoutAuthority means a Git request tried to select a checkout it does not own.
var ErrCheckoutAuthority = errors.New("agent Git commands for an agent use its assigned checkout")

// ResolveRepository leaves empty selections on the captured default service.
// Repository resolution touches the filesystem and only runs on a joined worker.
func ResolveRepository(ctx context.Context, git *gitrepo.Service, selected string, canSelect bool) (*gitrepo.Service, error) {
	if selected != "" && !canSelect {
		return nil, ErrCheckoutAuthority
	}
	if git == nil {
		return nil, errors.New("git service is unavailable")
	}
	if selected == "" {
		return git, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	service, err := git.Repository(selected)
	if err != nil {
		return nil, err
	}
	return service, ctx.Err()
}
