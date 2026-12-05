package langserver

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"crude/lsp/lspclient"
	"crude/lsp/lspclient/lspclienttest"
	"crude/types/insight"
	"crude/types/setting"
)

type signatureGateClient struct {
	lspclienttest.Client
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int64
}

func (c *signatureGateClient) RequestSignatureHelp(context.Context, string, int, int, insight.LSPSignatureContext) (insight.LSPSignatureHelp, error) {
	c.calls.Add(1)
	if c.entered != nil {
		close(c.entered)
		<-c.release
	}
	return insight.LSPSignatureHelp{Signatures: []insight.LSPSignature{{Label: "call(value int)", ActiveParameter: 0,
		Parameters: []insight.LSPSignatureParameter{{Label: "value int"}}}}}, nil
}

func TestSignatureManagerRequiresQualifiedBoundaryAndLiveRequest(t *testing.T) {
	for _, condition := range []string{"unqualified", "cancelled"} {
		t.Run(condition, func(t *testing.T) {
			root := t.TempDir()
			client := &signatureGateClient{Client: lspclienttest.Client{Owner: &lspclienttest.Runtime{}}}
			manager := New(nil, signatureGateRuntime{client})
			t.Cleanup(manager.Close)
			trustAnalysis(t, manager, root)
			source := editorSource(t, manager, filepath.Join(root, "main.go"), "package main\n")
			// A connected process is not yet a synchronized source. First wait
			// for the real send receipt, or startup can legitimately publish its
			// boundary after this test removes the one it intends to exercise.
			awaitLSP(t, func() bool {
				manager.mu.Lock()
				defer manager.mu.Unlock()
				doc := manager.documents[source.Path]
				return doc != nil && doc.opened && !doc.syncPending &&
					doc.boundary.Source.DocumentID == source.ID &&
					doc.boundary.Source.Revision == source.Revision
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if condition == "cancelled" {
				cancel()
			} else {
				manager.mu.Lock()
				manager.documents[source.Path].boundary = insight.Boundary{}
				manager.mu.Unlock()
			}
			help, err := manager.RequestSignatureHelp(ctx, source.Path, 0, 0, insight.LSPSignatureContext{})
			if err == nil || len(help.Signatures) != 0 || client.calls.Load() != 0 {
				t.Fatal("unqualified or cancelled request probed/accepted provider evidence", help, err, client.calls.Load())
			}
			if condition == "cancelled" && !errors.Is(err, context.Canceled) {
				t.Fatal("request cancellation lost its cause", err)
			}
		})
	}
}

type signatureGateRuntime struct{ client *signatureGateClient }

func (r signatureGateRuntime) NewClient(setting.LSPServerSpec, string, func() error) lspclient.Client {
	return r.client
}

func TestSignatureManagerRetainsSourceAndRejectsContextChange(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(map[bool]string{false: "exact", true: "changed-context"}[changed], func(t *testing.T) {
			root := t.TempDir()
			client := &signatureGateClient{Client: lspclienttest.Client{Owner: &lspclienttest.Runtime{}},
				entered: make(chan struct{}), release: make(chan struct{})}
			manager := New(nil, signatureGateRuntime{client})
			t.Cleanup(manager.Close)
			trustAnalysis(t, manager, root)
			source := editorSource(t, manager, filepath.Join(root, "main.go"), "package main\nvar x = call(1)\n")
			awaitLSP(t, func() bool { return manager.ServerReady() })
			type result struct {
				help insight.LSPSignatureHelp
				err  error
			}
			done := make(chan result, 1)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			go func() {
				help, err := manager.RequestSignatureHelp(ctx, source.Path, 1, 13, insight.LSPSignatureContext{})
				done <- result{help, err}
			}()
			select {
			case <-client.entered:
			case <-ctx.Done():
				close(client.release)
				t.Fatal("parameter request did not reach the exact synchronized client")
			}
			if changed {
				manager.NotifyWatchedFilesChanged(ctx, filepath.Join(root, "build-config"), 2)
			}
			close(client.release)
			got := <-done
			if changed {
				if got.err == nil || len(got.help.Signatures) != 0 {
					t.Fatal("changed context retained the old semantic answer", got)
				}
				return
			}
			owner, generation := manager.ContextCursor("")
			if got.err != nil || len(got.help.Signatures) != 1 ||
				got.help.Boundary.Source.DocumentID != source.ID || got.help.Boundary.Source.Revision != source.Revision ||
				got.help.Boundary.Source.Lifetime != source.AnalysisLifetime || got.help.Boundary.Source.WorkspaceGeneration != owner ||
				got.help.Boundary.Context.Generation != generation || got.help.Boundary.Producer.InstanceID == "" {
				t.Fatal("parameter answer lost exact source/provider/context qualification", got)
			}
		})
	}
}

func TestSignatureOldServerIntentCannotReachReplacement(t *testing.T) {
	root := t.TempDir()
	client := &signatureGateClient{Client: lspclienttest.Client{Owner: &lspclienttest.Runtime{}}}
	manager := New(nil, signatureGateRuntime{client})
	t.Cleanup(manager.Close)
	trustAnalysis(t, manager, root)
	source := editorSource(t, manager, filepath.Join(root, "main.go"), "package main\nvar _ = call(1)\n")
	awaitLSP(t, func() bool { return manager.AssistanceCapabilities(source.Path).Producer.InstanceID != "" })
	old := manager.AssistanceCapabilities(source.Path).Producer
	old.InstanceID = "retired-instance"
	result, err := manager.RequestSignatureHelp(t.Context(), source.Path, 1, 13, insight.LSPSignatureContext{Producer: old, TriggerKind: 3, IsRetrigger: true})
	if err == nil || len(result.Signatures) != 0 || client.calls.Load() != 0 {
		t.Fatal("retired-server context reached the replacement", result, err)
	}
}
