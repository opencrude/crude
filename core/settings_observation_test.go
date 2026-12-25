package core

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"crude/core/coreprotocol"
	"crude/types/setting"
	"crude/workspace"
)

func TestCapabilityObservationDoesNotWaitForSettingsWriter(t *testing.T) {
	setCoreTestHome(t, t.TempDir())
	entered, release := make(chan struct{}), make(chan struct{})
	runtime, err := New(func(root string) (*workspace.Workspace, error) {
		w := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, nil)
		w.OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
			close(entered)
			<-release
			next := w.AppDefaults()
			err := setting.ApplyEdits(&next, edits)
			return next, err
		}
		return w, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { close(release); _ = runtime.Close() })
	client, err := runtime.Connect("settings-observation")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	var attached coreprotocol.AttachResult
	if err := coreprotocol.Decode(callCore(t, client, "attach", "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: t.TempDir()}).Payload, &attached); err != nil {
		t.Fatal(err)
	}
	var settings coreprotocol.SettingsFetchResult
	if err := coreprotocol.Decode(callCore(t, client, "before", attached.WorkspaceID, coreprotocol.SettingsFetch, coreprotocol.Empty{}).Payload, &settings); err != nil {
		t.Fatal(err)
	}
	settings.Application.Accounts = nil
	raw, err := coreprotocol.Marshal(new(coreprotocol.ApplicationPreferencesRequest{Edits: []setting.Edit{}, ProxyURL: coreprotocol.SecretString{Keep: true}}))
	if err != nil {
		t.Fatal(err)
	}
	client.Dispatch(t.Context(), coreprotocol.Request{ID: "writer", Owner: client.Owner, WorkspaceID: attached.WorkspaceID, Method: coreprotocol.ApplicationPreferencesSave, Payload: raw})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("writer never entered its held persistence phase")
	}
	for i, method := range []string{coreprotocol.CapabilityRuntime, coreprotocol.CapabilitySnapshot} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		payload := mustTestPayload(coreprotocol.CapabilityRuntimeRequest{})
		if method == coreprotocol.CapabilitySnapshot {
			payload = mustTestPayload(coreprotocol.CapabilityActionRequest{})
		}
		result := client.Call(ctx, coreprotocol.Request{ID: string(rune('a' + i)), Owner: client.Owner, WorkspaceID: attached.WorkspaceID, Method: method, Payload: payload})
		cancel()
		if result.Error != nil {
			t.Fatalf("passive %s blocked behind writer: %v", method, result.Error)
		}
		if method != coreprotocol.CapabilityRuntime {
			continue
		}
		// A shell that looks again gets a few bytes while nothing changed.
		var seen, again coreprotocol.CapabilityResult
		if err := coreprotocol.Decode(result.Payload, &seen); err != nil || seen.Digest == "" || seen.Unchanged {
			t.Fatalf("first observation: digest %q unchanged %v: %v", seen.Digest, seen.Unchanged, err)
		}
		result = client.Call(t.Context(), coreprotocol.Request{ID: "again", Owner: client.Owner, WorkspaceID: attached.WorkspaceID, Method: method, Payload: mustTestPayload(coreprotocol.CapabilityRuntimeRequest{Known: seen.Digest})})
		if result.Error != nil {
			t.Fatal(result.Error)
		}
		if err := coreprotocol.Decode(result.Payload, &again); err != nil || !again.Unchanged || again.Digest != seen.Digest || len(again.Snapshot.Entries) != 0 {
			t.Fatalf("second observation was sent again: %+v: %v", again, err)
		}
	}
}
