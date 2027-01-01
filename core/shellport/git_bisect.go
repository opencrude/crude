package shellport

import (
	"context"

	"crude/workspace/gitrepo"
)

// GitBisect finds a regression in a separate checkout.
type GitBisect interface {
	StartBisect(ctx context.Context, start gitrepo.BisectStart) (gitrepo.BisectState, error)
	ReadBisect(ctx context.Context) (gitrepo.BisectState, error)
	MarkBisect(ctx context.Context, token string, mark gitrepo.BisectMark) (gitrepo.BisectState, error)
	UndoBisect(ctx context.Context, token string) (gitrepo.BisectState, error)
	StopBisect(ctx context.Context, token string, force bool) error
	RunBisectStep(ctx context.Context, token string, args []string) (gitrepo.BisectStep, error)
}
