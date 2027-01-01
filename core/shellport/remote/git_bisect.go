package remote

import (
	"context"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace/gitrepo"
)

var (
	_ shellport.GitBisect = gitService{}
)

func (g gitService) StartBisect(ctx context.Context, start gitrepo.BisectStart) (gitrepo.BisectState, error) {
	var out coreprotocol.GitStartBisectResult
	err := g.callRemoteTransfer(ctx, coreprotocol.GitStartBisect, &coreprotocol.GitStartBisectRequest{RepositoryRoot: g.root, Start: start}, &out)
	return out.State, err
}

func (g gitService) ReadBisect(ctx context.Context) (gitrepo.BisectState, error) {
	var out coreprotocol.GitReadBisectResult
	err := g.w.callCancellable(ctx, coreprotocol.GitReadBisect, &coreprotocol.GitReadBisectRequest{RepositoryRoot: g.root}, &out)
	return out.State, err
}

func (g gitService) MarkBisect(ctx context.Context, token string, mark gitrepo.BisectMark) (gitrepo.BisectState, error) {
	var out coreprotocol.GitMarkBisectResult
	err := g.callRemoteTransfer(ctx, coreprotocol.GitMarkBisect, &coreprotocol.GitMarkBisectRequest{RepositoryRoot: g.root, Token: token, Mark: mark}, &out)
	return out.State, err
}

func (g gitService) UndoBisect(ctx context.Context, token string) (gitrepo.BisectState, error) {
	var out coreprotocol.GitUndoBisectResult
	err := g.callRemoteTransfer(ctx, coreprotocol.GitUndoBisect, &coreprotocol.GitUndoBisectRequest{RepositoryRoot: g.root, Token: token}, &out)
	return out.State, err
}

func (g gitService) StopBisect(ctx context.Context, token string, force bool) error {
	return g.callRemoteTransfer(ctx, coreprotocol.GitStopBisect, &coreprotocol.GitStopBisectRequest{RepositoryRoot: g.root, Token: token, Force: force}, &coreprotocol.Empty{})
}

func (g gitService) RunBisectStep(ctx context.Context, token string, args []string) (gitrepo.BisectStep, error) {
	var out coreprotocol.GitRunBisectStepResult
	err := g.callRemoteTransfer(ctx, coreprotocol.GitRunBisectStep, &coreprotocol.GitRunBisectStepRequest{RepositoryRoot: g.root, Token: token, Args: args}, &out)
	return out.Step, err
}
