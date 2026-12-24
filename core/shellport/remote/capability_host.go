package remote

import (
	"context"
	"sync"

	"crude/agent/capability"
	"crude/core/coreclient"
	"crude/types/control"
)

type capabilityHostReader struct {
	client *coreclient.Client
	cancel context.CancelFunc
}

func (w *Workspace) StopCapabilityHost() {
	w.connMu.Lock()
	defer w.connMu.Unlock()
	w.hostEnabled = false
	if w.hostReader != nil {
		w.hostReader.cancel()
		w.hostReader = nil
	}
}
func (w *Workspace) StartCapabilityHost() {
	w.connMu.Lock()
	defer w.connMu.Unlock()
	w.hostEnabled = true
	w.startCapabilityHostLocked(w.client, w.id)
}

// Parent reconnect plumbing may call this after changing client/id. Registration
// is passive and never inherits the prior owner's lease, requests or transports.
func (w *Workspace) startCapabilityHostLocked(client *coreclient.Client, id string) {
	if !w.hostEnabled || client == nil || w.ctx.Err() != nil {
		return
	}
	if old := w.hostReader; old != nil {
		if old.client == client {
			return
		}
		old.cancel()
	}
	ctx, cancel := context.WithCancel(w.ctx)
	reader := &capabilityHostReader{client: client, cancel: cancel}
	w.hostReader = reader
	owner := client.Owner()
	// Shell paths are shell-owned; do not treat remote workspace paths as local.
	worker := capability.NewHostWorker(ctx, control.ShellOwner{ClientID: owner.ClientID, Epoch: owner.Epoch}, id, "")
	w.wg.Go(func() {
		defer func() {
			w.connMu.Lock()
			if w.hostReader == reader {
				w.hostReader = nil
			}
			w.connMu.Unlock()
		}()
		var calls sync.WaitGroup
		defer func() { cancel(); worker.Close(); calls.Wait() }()
		registerCtx, stop := context.WithTimeout(ctx, callTimeout)
		err := client.RegisterCapabilityHost(registerCtx, id)
		stop()
		if err != nil {
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-client.Done():
				return
			case request, ok := <-client.CapabilityHostRequests():
				if !ok {
					return
				}
				calls.Go(func() {
					reply := worker.Handle(ctx, request)
					replyCtx, stop := context.WithTimeout(ctx, callTimeout)
					defer stop()
					_ = client.ReplyCapabilityHost(replyCtx, id, reply)
				})
			}
		}
	})
}
