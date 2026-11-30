package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/core/coreprotocol"
	"crude/types/setting"
	"crude/workspace"
)

// lineLogger keeps log messages for assertions.
type lineLogger struct {
	mu    sync.Mutex
	lines []string
}

func (l *lineLogger) add(msg string, pairs ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	line := msg
	for _, p := range pairs {
		line += " " + strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(fmtAny(p), "\n", " "), "\t", " "))
	}
	l.lines = append(l.lines, line)
}
func (l *lineLogger) Info(_, msg string, pairs ...any)  { l.add(msg, pairs...) }
func (l *lineLogger) Warn(_, msg string, pairs ...any)  { l.add(msg, pairs...) }
func (l *lineLogger) Error(_, msg string, pairs ...any) { l.add(msg, pairs...) }
func (l *lineLogger) Debug(string, string, ...any)      {}
func (l *lineLogger) has(prefix string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.lines {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func fmtAny(v any) string {
	raw, _ := json.Marshal(v)
	return strings.Trim(string(raw), `"`)
}

func settingsQueueRuntime(t *testing.T, log workspace.Logger, commit func(setting.AccountChange) (setting.App, error)) (*Connection, string) {
	t.Helper()
	setCoreTestHome(t, t.TempDir())
	r, err := New(func(root string) (*workspace.Workspace, error) {
		ws := workspace.NewWorkspace(root, "", "test", setting.Settings{}, log)
		ws.SetAppDefaults(setting.App{Accounts: map[string]provider.Account{"one": {ID: "one", ProviderID: "p", Label: "before"}}})
		ws.OnAppAccountCommit = commit
		ws.OnAppPreferencesCommit = func([]setting.Edit) (setting.App, error) { return ws.AppDefaults(), nil }
		return ws, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	c, err := r.Connect("queue-client")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	attached := callCore(t, c, "attach", "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: t.TempDir()})
	var owner coreprotocol.AttachResult
	if err := coreprotocol.Decode(attached.Payload, &owner); err != nil {
		t.Fatal(err)
	}
	return c, owner.WorkspaceID
}

func dispatchCore(t *testing.T, c *Connection, id, ws, method string, value any) <-chan coreprotocol.Response {
	t.Helper()
	raw, err := testPayload(value)
	if err != nil {
		t.Fatal(err)
	}
	return c.Dispatch(context.Background(), coreprotocol.Request{ID: id, Owner: c.Owner, WorkspaceID: ws, Method: method, Payload: raw})
}

// A custom agent's account whose endpoint never answers must not hold the
// settings lane: Settings stayed at "Saving…" behind its model list.
func TestModelListOfASilentEndpointDoesNotBlockSettingsSave(t *testing.T) {
	release := make(chan struct{})
	reached := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case reached <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
		http.Error(w, "gone", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	defer close(release)
	c, ws := settingsQueueRuntime(t, coreTestLogger{}, nil)
	draft := coreprotocol.AccountDraft{ID: "custom-agent", ProviderID: "custom", Label: "Custom",
		Connection: provider.Template{Name: "Gateway", ProviderURL: server.URL + "/v1", APIStandard: "openai", AuthType: provider.AuthBearer},
		Endpoint:   coreprotocol.SecretString{Value: coreprotocol.Ptr(server.URL + "/v1")},
		APIKey:     coreprotocol.SecretString{Value: coreprotocol.Ptr("key")}}
	models := dispatchCore(t, c, "models", ws, coreprotocol.AccountModels, coreprotocol.AccountModelsRequest{AccountID: "custom-agent", Draft: &draft})
	select {
	case <-reached:
	case result := <-models:
		t.Fatalf("the model list must reach the silent endpoint first: %+v", result.Error)
	case <-time.After(10 * time.Second):
		t.Fatal("the model list never reached the endpoint")
	}
	saved := dispatchCore(t, c, "save", ws, coreprotocol.ApplicationPreferencesSave,
		coreprotocol.ApplicationPreferencesRequest{Edits: []setting.Edit{}, ProxyURL: coreprotocol.SecretString{Keep: true}})
	select {
	case result := <-saved:
		if result.Error != nil {
			t.Fatal("the save failed:", result.Error)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Settings save waited behind a model list that waits on the network")
	}
}

// A save that waits behind another settings operation is logged, and the
// shell can withdraw it with a definite "nothing was changed".
func TestQueuedSettingsSaveIsLoggedAndWithdrawnOnCancel(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	log := &lineLogger{}
	c, ws := settingsQueueRuntime(t, log, func(change setting.AccountChange) (setting.App, error) {
		close(entered)
		<-release
		return setting.App{Accounts: map[string]provider.Account{"one": *change.After}}, nil
	})
	draft := coreprotocol.AccountDraft{ID: "one", ProviderID: "p", Label: "after", Endpoint: coreprotocol.SecretString{Keep: true}}
	changed := dispatchCore(t, c, "change", ws, coreprotocol.AccountChange, coreprotocol.AccountChangeRequest{ID: "one", After: &draft})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("account change did not start")
	}
	saved := dispatchCore(t, c, "save", ws, coreprotocol.ApplicationPreferencesSave,
		coreprotocol.ApplicationPreferencesRequest{Edits: []setting.Edit{}, ProxyURL: coreprotocol.SecretString{Keep: true}})
	callCore(t, c, "barrier", ws, coreprotocol.Snapshot, coreprotocol.Empty{})
	if !log.has("settings_queued method " + coreprotocol.ApplicationPreferencesSave + " behind " + coreprotocol.AccountChange) {
		t.Fatalf("a waiting save must name what it waits for in core.log: %q", log.lines)
	}
	cancelled := callCore(t, c, "cancel", ws, coreprotocol.CancelRequest, coreprotocol.CancelRequestPayload{RequestID: "save"})
	var ok coreprotocol.BoolResult
	if err := coreprotocol.Decode(cancelled.Payload, &ok); err != nil || !ok.OK {
		t.Fatalf("a queued save must be withdrawn: %+v %v", ok, err)
	}
	select {
	case result := <-saved:
		if result.Error == nil || result.Error.Code != "cancelled" || !strings.Contains(result.Error.Message, "Nothing was changed: an account change is still running") {
			t.Fatalf("withdrawn save must say nothing changed and why: %+v", result.Error)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("withdrawn save never answered")
	}
	close(release)
	if result := <-changed; result.Error != nil {
		t.Fatal(result.Error)
	}
}
