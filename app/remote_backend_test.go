package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/core/coreprotocol"
	"crude/core/remoteconn"
	"crude/core/remotelink"
	"crude/core/shellport"
	"crude/types/usertext"
)

// memoryKeyring keeps device seeds in memory for one test. A broken keyring
// fails every call, like a desktop without a secret service.
type memoryKeyring struct {
	mu     sync.Mutex
	values map[string]string
	broken bool
}

func (k *memoryKeyring) Get(service, account string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.broken {
		return "", errors.New("no secret service")
	}
	v, ok := k.values[service+"/"+account]
	if !ok {
		return "", remoteconn.ErrNotFound
	}
	return v, nil
}

func (k *memoryKeyring) Set(service, account, value string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.broken {
		return errors.New("no secret service")
	}
	if k.values == nil {
		k.values = map[string]string{}
	}
	k.values[service+"/"+account] = value
	return nil
}

func (k *memoryKeyring) Delete(service, account string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.broken {
		return errors.New("no secret service")
	}
	delete(k.values, service+"/"+account)
	return nil
}

func (k *memoryKeyring) count() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.values)
}

// remoteKeyringSettles waits until the keyring holds n identities. A pairing
// that ends without Finish removes its identity on its own goroutine.
func remoteKeyringSettles(t *testing.T, k *memoryKeyring, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for k.count() != n {
		if time.Now().After(deadline) {
			t.Fatalf("keyring holds %d identities, want %d", k.count(), n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func remoteBackendFixture(t *testing.T) *remoteBackendManager {
	t.Helper()
	m, err := newRemoteBackendManager(t.TempDir(), "test-device", nil)
	if err != nil {
		t.Fatal(err)
	}
	m.keyring = &memoryKeyring{}
	return m
}

// remoteOwnerAnswers answers the next pairing request on the host the way
// its owner does after comparing the emoji, and returns the request.
func remoteOwnerAnswers(t *testing.T, h *coreRemote, accept bool) <-chan coreprotocol.RemotePairingRequest {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	if _, err := h.access.OpenPairing(ctx); err != nil {
		cancel()
		t.Fatal(err)
	}
	out := make(chan coreprotocol.RemotePairingRequest, 1)
	go func() {
		defer cancel()
		for revision := uint64(0); ; {
			view, err := h.access.Watch(ctx, revision)
			if err != nil {
				close(out)
				return
			}
			revision = view.Revision
			if len(view.Pairing.Requests) > 0 {
				request := view.Pairing.Requests[0]
				_ = h.access.Decide(ctx, request.ID, accept)
				out <- request
				return
			}
		}
	}()
	return out
}

func TestRemoteBackendPairsThroughTheEndpoint(t *testing.T) {
	h, _ := remoteHostFixture(t, remoteHostSettings(t, true))
	m := remoteBackendFixture(t)
	keys := m.keyring.(*memoryKeyring)
	address := strings.TrimSuffix(remoteHostAddress(h), "/")
	answered := remoteOwnerAnswers(t, h, true)
	c := remoteconn.Connection{ID: "phone-core", Name: "Host", URL: address}
	pairing, err := m.Pair(t.Context(), shellport.RemoteConnectionDraft{Connection: c, Pin: h.access.Fingerprint()})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pairing.(*remotePairing).GoString(), "seed") {
		t.Fatal("pairing printed private state")
	}
	// The identity is saved before the host sees the request.
	if keys.count() != 1 {
		t.Fatalf("keyring holds %d identities during the pairing", keys.count())
	}
	status, err := pairing.Finish(t.Context(), true)
	if err != nil || status.State != "connected" || status.Carrier != "web" {
		t.Fatalf("finish: %+v %v", status, err)
	}
	request := <-answered
	if pairing.HostFingerprint() != h.access.Fingerprint() || strings.Join(request.Emoji, "") != strings.Join(pairing.Emoji(), "") || len(pairing.EmojiNames()) != len(request.EmojiNames) {
		t.Fatalf("host and device emoji differ: %v %v", request.Emoji, pairing.Emoji())
	}
	snapshot, err := m.Snapshot(t.Context())
	if err != nil || len(snapshot.Connections) != 1 || snapshot.Connections[0].Fingerprint != h.access.Fingerprint() || snapshot.Connections[0].URL != address {
		t.Fatalf("saved: %+v %v", snapshot, err)
	}
	if status, err := m.Test(t.Context(), c.ID); err != nil || status.State != "connected" {
		t.Fatalf("test of the saved connection: %+v %v", status, err)
	}
	// A paired connection does not pair again over itself.
	if _, err := m.Pair(t.Context(), shellport.RemoteConnectionDraft{Connection: c}); err == nil {
		t.Fatal("a paired connection paired again")
	}
	// The folders of the other computer can be browsed before a workspace
	// opens there.
	folders, err := m.Folders(t.Context(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "project"), 0o755); err != nil {
		t.Fatal(err)
	}
	listing, err := folders.Browse(t.Context(), coreprotocol.StartupBrowseRequest{Path: root})
	if err != nil || len(listing.Entries) != 1 || listing.Entries[0].Name != "project" || !listing.Entries[0].IsDir {
		t.Fatalf("remote folders: %+v %v", listing, err)
	}
	if err := folders.Close(); err != nil {
		t.Fatal(err)
	}
	// A revoked device needs a new pairing.
	view, err := h.access.View(t.Context())
	if err != nil || len(view.Devices) != 1 {
		t.Fatalf("host devices: %+v %v", view, err)
	}
	if err := h.access.Revoke(t.Context(), view.Devices[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Test(t.Context(), c.ID); err == nil {
		t.Fatal("revoked device connected")
	}
	if err := m.Remove(t.Context(), c.ID); err != nil {
		t.Fatal(err)
	}
	if keys.count() != 0 {
		t.Fatal("Remove kept the device identity")
	}
}

func TestRemoteBackendPairingThatStopsSavesNothing(t *testing.T) {
	h, _ := remoteHostFixture(t, remoteHostSettings(t, true))
	address := strings.TrimSuffix(remoteHostAddress(h), "/")
	draft := shellport.RemoteConnectionDraft{Connection: remoteconn.Connection{ID: "host", Name: "Host", URL: address}, Pin: h.access.Fingerprint()}
	userText := func(err error) string {
		var text usertext.InputError
		if !errors.As(err, &text) {
			return ""
		}
		return text.UserText()
	}
	nothingSaved := func(t *testing.T, m *remoteBackendManager) {
		t.Helper()
		remoteKeyringSettles(t, m.keyring.(*memoryKeyring), 0)
		// The keyring entry goes first, under the identity file's lock; the
		// file write follows. Get takes the same lock, so it returns only
		// after the cleanup is finished and the test folder is quiet.
		secrets, err := m.secrets(false, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := secrets.Get(t.Context(), draft.Connection.ID); !errors.Is(err, remoteconn.ErrNotFound) {
			t.Fatalf("a pairing that stopped kept its device identity: %v", err)
		}
		if snapshot, _ := m.Snapshot(t.Context()); len(snapshot.Connections) != 0 {
			t.Fatal("a pairing that stopped saved a connection")
		}
	}

	t.Run("emoji differ", func(t *testing.T) {
		m := remoteBackendFixture(t)
		if _, err := h.access.OpenPairing(t.Context()); err != nil {
			t.Fatal(err)
		}
		pairing, err := m.Pair(t.Context(), draft)
		if err != nil {
			t.Fatal(err)
		}
		remoteWaitRequests(t, h, 1)
		if _, err := pairing.Finish(t.Context(), false); !strings.Contains(userText(err), "did not match") {
			t.Fatalf("mismatch: %v", err)
		}
		if _, err := pairing.Finish(t.Context(), true); err == nil {
			t.Fatal("finished pairing answered twice")
		}
		// The device's no ends the request on the host too.
		view := remoteWaitRequests(t, h, 0)
		if len(view.Devices) != 0 {
			t.Fatalf("host registered a device whose person said no: %+v", view.Devices)
		}
		h.access.ClosePairing()
		nothingSaved(t, m)
	})

	t.Run("cancelled", func(t *testing.T) {
		m := remoteBackendFixture(t)
		if _, err := h.access.OpenPairing(t.Context()); err != nil {
			t.Fatal(err)
		}
		pairing, err := m.Pair(t.Context(), draft)
		if err != nil {
			t.Fatal(err)
		}
		pairing.Cancel()
		h.access.ClosePairing()
		nothingSaved(t, m)
	})

	t.Run("owner refuses", func(t *testing.T) {
		m := remoteBackendFixture(t)
		remoteOwnerAnswers(t, h, false)
		pairing, err := m.Pair(t.Context(), draft)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pairing.Finish(t.Context(), true); !strings.Contains(userText(err), "refused") {
			t.Fatalf("refusal: %v", err)
		}
		nothingSaved(t, m)
	})

	t.Run("window closed", func(t *testing.T) {
		m := remoteBackendFixture(t)
		h.access.ClosePairing()
		if _, err := m.Pair(t.Context(), draft); !strings.Contains(userText(err), "not pairing") {
			t.Fatalf("closed window: %v", err)
		}
		nothingSaved(t, m)
	})

	t.Run("wrong core", func(t *testing.T) {
		m := remoteBackendFixture(t)
		remoteOwnerAnswers(t, h, true)
		wrong := draft
		wrong.Pin = strings.Repeat("a", len(h.access.Fingerprint()))
		if _, err := m.Pair(t.Context(), wrong); !strings.Contains(userText(err), "intercepting") {
			t.Fatalf("wrong pin: %v", err)
		}
		h.access.ClosePairing()
		nothingSaved(t, m)
	})

	t.Run("no keychain", func(t *testing.T) {
		m := remoteBackendFixture(t)
		m.keyring.(*memoryKeyring).broken = true
		if _, err := h.access.OpenPairing(t.Context()); err != nil {
			t.Fatal(err)
		}
		defer h.access.ClosePairing()
		if _, err := m.Pair(t.Context(), draft); !errors.Is(err, shellport.ErrRemoteIdentityStorage) {
			t.Fatalf("pairing without a keychain: %v", err)
		}
		// Nothing reached the host: its window waits for another device.
		if view, err := h.access.View(t.Context()); err != nil || len(view.Pairing.Requests) != 0 || !view.Pairing.Open {
			t.Fatalf("a failed keychain sent a request: %+v %v", view.Pairing, err)
		}
		// With consent, a private file holds the identity instead.
		consented := draft
		consented.AllowFileFallback = true
		pairing, err := m.Pair(t.Context(), consented)
		if err != nil {
			t.Fatal(err)
		}
		pairing.Cancel()
		// The stopped pairing removes the identity it saved in the file, as
		// it does from a keychain: wait for that before the profile goes.
		secrets, err := m.secrets(true, nil)
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			_, err := secrets.Get(t.Context(), draft.Connection.ID)
			if errors.Is(err, remoteconn.ErrNotFound) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the stopped pairing kept its file identity: %v", err)
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
}

// A connection that an older Crude saved for SSH keeps its name and needs
// an address and a new pairing before it connects.
func TestRemoteBackendUnpairedConnectionNeedsPairing(t *testing.T) {
	m := remoteBackendFixture(t)
	old := remoteconn.Connection{ID: "build", Name: "Build server"}
	if err := m.store.Save(t.Context(), old); err == nil {
		t.Fatal("an unpaired connection was saved")
	}
	paired := remoteconn.Connection{ID: "web", Name: "Web", URL: "https://host.example.ts.net", Fingerprint: remoteTestFingerprint(t)}
	if err := m.store.Save(t.Context(), paired); err != nil {
		t.Fatal(err)
	}
	// Saved without a device identity: it asks for a new pairing.
	if _, err := m.Test(t.Context(), paired.ID); !errors.Is(err, errNeedsPairing) {
		t.Fatalf("test without identity: %v", err)
	}
	if _, err := m.Folders(t.Context(), paired.ID); !errors.Is(err, errNeedsPairing) {
		t.Fatalf("folders without identity: %v", err)
	}
	if _, err := m.Pair(t.Context(), shellport.RemoteConnectionDraft{Connection: remoteconn.Connection{ID: "x", Name: "X", URL: "ssh://host"}}); err == nil {
		t.Fatal("an SSH address paired")
	}
}

func remoteTestFingerprint(t *testing.T) string {
	t.Helper()
	identity, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return identity.Public().Fingerprint()
}

// remoteWaitRequests waits until the host shows n pairing requests.
func remoteWaitRequests(t *testing.T, h *coreRemote, n int) coreprotocol.RemoteAccessView {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for revision := uint64(0); ; {
		view, err := h.access.Watch(ctx, revision)
		if err != nil {
			t.Fatalf("waiting for %d pairing requests: %v", n, err)
		}
		if len(view.Pairing.Requests) == n {
			return view
		}
		revision = view.Revision
	}
}

func TestRemoteBackendDeviceNameFits(t *testing.T) {
	if name := remoteDeviceName("work"); name == "" || len(name) > 64 {
		t.Fatalf("device name %q", name)
	}
}
