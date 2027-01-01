package gitservice

import (
	"context"
	"errors"
	"time"

	"crude/core/coreprotocol"
	"crude/internal/network"
	"crude/workspace/gitrepo"
)

// PrepareBisect binds a search to a selected worktree and its current trust.
func PrepareBisect(request coreprotocol.Request, git *gitrepo.Service, canSelect bool, trusted func() bool) (func(context.Context) coreprotocol.Response, bool) {
	resolve := func(ctx context.Context, root string) (*gitrepo.Service, error) {
		if !canSelect || root == "" {
			return nil, ErrCheckoutAuthority
		}
		if request.Method != coreprotocol.GitReadBisect && request.Method != coreprotocol.GitStopBisect && !trusted() {
			return nil, errors.New("trust this workspace before testing commits")
		}
		return ResolveRepository(ctx, git, root, canSelect)
	}
	switch request.Method {
	case coreprotocol.GitStartBisect:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitStartBisectRequest) (coreprotocol.GitStartBisectResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitStartBisectResult{}, err
			}
			value, err := service.StartBisect(ctx, in.Start)
			return coreprotocol.GitStartBisectResult{State: value}, err
		})
	case coreprotocol.GitReadBisect:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitReadBisectRequest) (coreprotocol.GitReadBisectResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitReadBisectResult{}, err
			}
			value, err := service.ReadBisect(ctx)
			if err != nil && value.Token != "" {
				value.Problem = err.Error()
				err = nil
			}
			return coreprotocol.GitReadBisectResult{State: value}, err
		})
	case coreprotocol.GitMarkBisect:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitMarkBisectRequest) (coreprotocol.GitMarkBisectResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitMarkBisectResult{}, err
			}
			value, err := service.MarkBisect(ctx, in.Token, in.Mark)
			return coreprotocol.GitMarkBisectResult{State: value}, err
		})
	case coreprotocol.GitUndoBisect:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitUndoBisectRequest) (coreprotocol.GitUndoBisectResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitUndoBisectResult{}, err
			}
			value, err := service.UndoBisect(ctx, in.Token)
			return coreprotocol.GitUndoBisectResult{State: value}, err
		})
	case coreprotocol.GitStopBisect:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitStopBisectRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, service.StopBisect(ctx, in.Token, in.Force)
		})
	case coreprotocol.GitRunBisectStep:
		return Bind(request, func(ctx context.Context, in coreprotocol.GitRunBisectStepRequest) (coreprotocol.GitRunBisectStepResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitRunBisectStepResult{}, err
			}
			value, err := service.RunBisectStep(ctx, in.Token, gitrepo.BisectCommand{Argv: in.Args, Env: network.RouteOf(ctx).Environ(), Timeout: 10 * time.Minute})
			return coreprotocol.GitRunBisectStepResult{Step: value}, err
		})
	default:
		return nil, false
	}
}
