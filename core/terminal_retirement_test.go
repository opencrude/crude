//go:build unix

package core

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"crude/core/coreprotocol"
	"crude/workspace/terminalruntime"
)

func TestTerminalDisconnectRetiresAttachments(t *testing.T) {
	r, root := resourceRuntime(t)
	peer, ws := resourceConnection(t, r, root, "peer")
	var info terminalruntime.Info
	decodeResource(t, callCore(t, peer, "create", ws, coreprotocol.TerminalCreate,
		terminalruntime.CreateOptions{Command: "/bin/cat", Cols: 30, Rows: 4}), &info)
	service := r.actors()[0].ws.Terminals
	var retired []*Connection
	for cycle := range 18 {
		for _, id := range []string{"returning", fmt.Sprintf("guest-%d", cycle)} {
			client, _ := resourceConnection(t, r, root, id)
			var lease terminalruntime.Lease
			decodeResource(t, callCore(t, client, fmt.Sprintf("claim-%d", cycle), ws, coreprotocol.TerminalControl,
				coreprotocol.TerminalIDRequest{ID: info.ID}), &lease)
			callCore(t, client, "detach", ws, coreprotocol.Detach, coreprotocol.Empty{})
			callCore(t, client, "return", "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root})
			callCore(t, client, fmt.Sprintf("reclaim-%d", cycle), ws, coreprotocol.TerminalControl,
				coreprotocol.TerminalIDRequest{ID: info.ID})
			if err := service.Input(lease, []byte("stale")); !errors.Is(err, terminalruntime.ErrControl) {
				t.Fatalf("old lease regained input after reattachment: %v", err)
			}
			client.Close()
			retired = append(retired, client)
		}
	}
	var current terminalruntime.Lease
	decodeResource(t, callCore(t, peer, "peer-claim", ws, coreprotocol.TerminalControl, coreprotocol.TerminalIDRequest{ID: info.ID}), &current)
	for _, client := range retired {
		result := <-dispatchCore(t, client, "late", ws, coreprotocol.TerminalControl, coreprotocol.TerminalIDRequest{ID: info.ID, TakeOver: true})
		if result.Error == nil || result.Error.Code != "detached" {
			t.Fatalf("delayed takeover revived %v: %v", client.Owner, result.Error)
		}
	}
	if err := service.Input(current, []byte("ok\n")); err != nil {
		t.Fatal(err)
	}
	callCore(t, peer, "close", ws, coreprotocol.TerminalClose, coreprotocol.TerminalIDRequest{ID: info.ID})
}

func TestTerminalSameConnectionReattachDrainsOldClaims(t *testing.T) {
	r, root := resourceRuntime(t)
	client, ws := resourceConnection(t, r, root, "window")
	var info terminalruntime.Info
	decodeResource(t, callCore(t, client, "create", ws, coreprotocol.TerminalCreate,
		terminalruntime.CreateOptions{Command: "/bin/cat", Cols: 30, Rows: 4}), &info)
	a := r.actors()[0]
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	release := make(chan struct{})
	if !a.terminalLane.Submit(func(context.Context) {
		select {
		case <-release:
		case <-ctx.Done():
		}
	}) {
		t.Fatal("terminal lane rejected barrier")
	}
	claim := coreprotocol.TerminalIDRequest{ID: info.ID}
	old := dispatchCore(t, client, "old", ws, coreprotocol.TerminalControl, claim)
	var pendingView context.Context
	if err := a.inspect(ctx, func() { pendingView = a.subscribers[client].ctx }); err != nil {
		t.Fatal(err)
	}
	callCore(t, client, "detach", ws, coreprotocol.Detach, coreprotocol.Empty{})
	callCore(t, client, "reattach", "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root})
	if pendingView.Err() == nil {
		t.Fatal("old private output opens survived reattachment")
	}
	fresh := dispatchCore(t, client, "fresh", ws, coreprotocol.TerminalControl, claim)
	close(release)
	if result := <-old; result.Error == nil || result.Error.Code != coreprotocol.FaultTerminalControl {
		t.Fatalf("old claim crossed reattachment: %+v", result.Error)
	}
	result := <-fresh
	if result.Error != nil {
		t.Fatalf("reattached window cannot control retained terminal: %v", result.Error)
	}
	var lease terminalruntime.Lease
	decodeResource(t, result, &lease)
	callCore(t, client, "input", ws, coreprotocol.TerminalInput, coreprotocol.TerminalInputRequest{Lease: lease, Kind: "text", Text: "ok\n"})
	callCore(t, client, "close", ws, coreprotocol.TerminalClose, claim)
}
