package core

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/types/usertext"
	"crude/workspace/kernelruntime"
)

// notebookKernelMethod reports whether method belongs to the kernel service.
func notebookKernelMethod(method string) bool {
	switch method {
	case coreprotocol.NotebookKernelSpecs, coreprotocol.NotebookKernelList, coreprotocol.NotebookKernelStart,
		coreprotocol.NotebookKernelExecute, coreprotocol.NotebookKernelEvents, coreprotocol.NotebookKernelInput,
		coreprotocol.NotebookKernelInterrupt, coreprotocol.NotebookKernelRestart, coreprotocol.NotebookKernelShutdown,
		coreprotocol.NotebookKernelComplete:
		return true
	}
	return false
}

// prepareNotebookKernels binds kernel calls to the workspace kernel service.
// The service lifetime is fixed until the actor joins its workers, and an
// events call stops when the actor stops so a long wait never holds shutdown.
func (a *actor) prepareNotebookKernels(request coreprotocol.Request, root string) (func(context.Context) coreprotocol.Response, bool) {
	if !notebookKernelMethod(request.Method) {
		return nil, false
	}
	kernels := a.ws.Kernels
	if kernels == nil || root != a.ws.RootPath {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "unavailable", usertext.InputError("Notebook kernels belong to the attached workspace."))
		}, true
	}
	trusted := a.ws.EffectiveAnalysisSettings().Trusted()
	const trustMessage = "Trust this folder before you connect or run a kernel."
	switch request.Method {
	case coreprotocol.NotebookKernelStart, coreprotocol.NotebookKernelExecute, coreprotocol.NotebookKernelRestart,
		coreprotocol.NotebookKernelInput, coreprotocol.NotebookKernelComplete:
		if !trusted {
			return func(context.Context) coreprotocol.Response {
				return rpccall.FaultOf(request, "restricted", usertext.InputError(trustMessage))
			}, true
		}
	}
	switch request.Method {
	case coreprotocol.NotebookKernelSpecs:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.NotebookKernelSpecsRequest) (coreprotocol.NotebookKernelSpecsResult, error) {
			if !trusted && in.Source != (kernelruntime.SourceRequest{}) {
				return coreprotocol.NotebookKernelSpecsResult{}, usertext.InputError(trustMessage)
			}
			specs, err := kernels.Catalog(ctx, in.Source)
			return coreprotocol.NotebookKernelSpecsResult{Specs: specs}, err
		})
	case coreprotocol.NotebookKernelList:
		return serviceCall(request, func(context.Context, coreprotocol.Empty) (coreprotocol.NotebookKernelListResult, error) {
			return coreprotocol.NotebookKernelListResult{Kernels: kernels.List()}, nil
		})
	case coreprotocol.NotebookKernelStart:
		rootPath := a.ws.RootPath
		return serviceCall(request, func(ctx context.Context, in coreprotocol.NotebookKernelStartRequest) (coreprotocol.NotebookKernelInfoResult, error) {
			path, err := notebookPath(rootPath, in.Path)
			if err != nil {
				return coreprotocol.NotebookKernelInfoResult{}, err
			}
			info, err := kernels.Start(ctx, kernelruntime.StartRequest{Notebook: path, Spec: in.Spec, SourceID: in.SourceID})
			return coreprotocol.NotebookKernelInfoResult{Info: info}, err
		})
	case coreprotocol.NotebookKernelExecute:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.NotebookKernelExecuteRequest) (coreprotocol.NotebookKernelExecuteResult, error) {
			run, err := kernels.Execute(ctx, in.Execute)
			return coreprotocol.NotebookKernelExecuteResult{Run: run}, err
		})
	case coreprotocol.NotebookKernelEvents:
		stopping := a.ctx
		return serviceCall(request, func(ctx context.Context, in coreprotocol.NotebookKernelEventsRequest) (coreprotocol.NotebookKernelEventsResult, error) {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			if stopping != nil {
				stop := context.AfterFunc(stopping, cancel)
				defer stop()
			}
			page, err := kernels.Events(ctx, in.Events)
			return coreprotocol.NotebookKernelEventsResult{Page: page}, err
		})
	case coreprotocol.NotebookKernelInput:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.NotebookKernelInputRequest) (coreprotocol.Empty, error) {
			return coreprotocol.Empty{}, kernels.InputReply(ctx, in.Kernel, in.RunID, in.Value)
		})
	case coreprotocol.NotebookKernelInterrupt:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.NotebookKernelRequest) (coreprotocol.Empty, error) {
			return coreprotocol.Empty{}, kernels.Interrupt(ctx, in.Kernel)
		})
	case coreprotocol.NotebookKernelRestart:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.NotebookKernelRequest) (coreprotocol.NotebookKernelInfoResult, error) {
			info, err := kernels.Restart(ctx, in.Kernel)
			return coreprotocol.NotebookKernelInfoResult{Info: info}, err
		})
	case coreprotocol.NotebookKernelShutdown:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.NotebookKernelRequest) (coreprotocol.Empty, error) {
			return coreprotocol.Empty{}, kernels.Shutdown(ctx, in.Kernel)
		})
	default:
		return serviceCall(request, func(ctx context.Context, in coreprotocol.NotebookKernelCompleteRequest) (coreprotocol.NotebookKernelCompleteResult, error) {
			reply, err := kernels.Complete(ctx, in.Kernel, in.Code, in.Cursor)
			return coreprotocol.NotebookKernelCompleteResult{Reply: reply}, err
		})
	}
}

// notebookPath resolves a notebook path against the project root. Shells can
// open files outside the project, so an absolute path stays as it is.
func notebookPath(root, path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("the notebook has no path; save it first")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	return filepath.Clean(path), nil
}
