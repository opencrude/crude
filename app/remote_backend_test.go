package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/remoteconn"
	"crude/core/remotelink"
	"crude/core/shellport"
	"crude/core/shellport/remote"
	"crude/types/usertext"
)

// memoryKeyring keeps device seeds in memory for one test.
type memoryKeyring struct {
	mu     sync.Mutex
	values map[string]string
}

func (k *memoryKeyring) Get(service, account string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.values[service+"/"+account]
	if !ok {
		return "", remoteconn.ErrNotFound
	}
	return v, nil
}

func (k *memoryKeyring) Set(service, account, value string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.values == nil {
		k.values = map[string]string{}
	}
	k.values[service+"/"+account] = value
	return nil
}

func (k *memoryKeyring) Delete(service, account string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.values, service+"/"+account)
	return nil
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
	address := strings.TrimSuffix(remoteHostAddress(h), "/")
	answered := remoteOwnerAnswers(t, h, true)
	c := remoteconn.Connection{ID: "phone-core", Name: "Host", Kind: remoteconn.KindWeb, URL: address}
	pairing, err := m.Pair(t.Context(), shellport.RemoteConnectionDraft{Connection: c, Pin: h.access.Fingerprint()})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pairing.(*remotePairing).GoString(), "seed") {
		t.Fatal("pairing printed private state")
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
	if err != nil || len(snapshot.Connections) != 1 || snapshot.Connections[0].Fingerprint != h.access.Fingerprint() {
		t.Fatalf("saved: %+v %v", snapshot, err)
	}
	saved := snapshot.Connections[0]
	if status, err := m.Test(t.Context(), saved); err != nil || status.State != "connected" {
		t.Fatalf("test of the saved connection: %+v %v", status, err)
	}
	// A saved device identity is never used for another address or core.
	moved := saved
	moved.URL = "http://127.0.0.1:1"
	if _, err := m.Test(t.Context(), moved); err == nil {
		t.Fatal("changed address used the saved identity")
	}
	if _, err := m.Save(t.Context(), shellport.RemoteConnectionDraft{Connection: moved}); !errors.Is(err, errNeedsPairing) {
		t.Fatalf("changed address saved: %v", err)
	}
	// Renaming keeps the pairing.
	renamed := saved
	renamed.Name = "Renamed host"
	if _, err := m.Save(t.Context(), shellport.RemoteConnectionDraft{Connection: renamed}); err != nil {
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
	if _, err := m.Test(t.Context(), renamed); err == nil {
		t.Fatal("revoked device connected")
	}
}

func TestRemoteBackendPairingThatStopsSavesNothing(t *testing.T) {
	h, _ := remoteHostFixture(t, remoteHostSettings(t, true))
	address := strings.TrimSuffix(remoteHostAddress(h), "/")
	draft := shellport.RemoteConnectionDraft{Connection: remoteconn.Connection{ID: "host", Name: "Host", Kind: remoteconn.KindWeb, URL: address}, Pin: h.access.Fingerprint()}
	userText := func(err error) string {
		var text usertext.InputError
		if !errors.As(err, &text) {
			return ""
		}
		return text.UserText()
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
		snapshot, _ := m.Snapshot(t.Context())
		if len(snapshot.Connections) != 0 {
			t.Fatal("stopped pairing saved a connection")
		}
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
		snapshot, _ := m.Snapshot(t.Context())
		if len(snapshot.Connections) != 0 {
			t.Fatal("refused pairing saved a connection")
		}
	})

	t.Run("window closed", func(t *testing.T) {
		m := remoteBackendFixture(t)
		h.access.ClosePairing()
		if _, err := m.Pair(t.Context(), draft); !strings.Contains(userText(err), "not pairing") {
			t.Fatalf("closed window: %v", err)
		}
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
	})
}

func TestRemoteBackendFailedTestNeverSaves(t *testing.T) {
	m := remoteBackendFixture(t)
	c := remoteconn.Connection{ID: "one", Name: "SSH host", Kind: remoteconn.KindSSH, Host: "my-alias"}
	calls := 0
	m.ssh = func(got remoteconn.Connection) remote.Dialer {
		if got != c {
			t.Fatal("changed connection")
		}
		return func(context.Context, string) (*coreclient.Client, error) {
			calls++
			return nil, errors.New("host key rejected")
		}
	}
	if _, err := m.Save(t.Context(), shellport.RemoteConnectionDraft{Connection: c}); err == nil {
		t.Fatal("failed connection saved")
	}
	s, err := m.Snapshot(t.Context())
	if err != nil || len(s.Connections) != 0 || calls != 1 {
		t.Fatalf("snapshot=%+v calls=%d err=%v", s, calls, err)
	}
}

func TestRemoteBackendWebNeedsPairing(t *testing.T) {
	m := remoteBackendFixture(t)
	c := remoteconn.Connection{ID: "web", Name: "Web", Kind: remoteconn.KindWeb, URL: "https://host.example.ts.net", Fingerprint: strings.Repeat("b", len(remoteTestFingerprint(t)))}
	if _, err := m.Save(t.Context(), shellport.RemoteConnectionDraft{Connection: c}); !errors.Is(err, errNeedsPairing) {
		t.Fatalf("unpaired web connection saved: %v", err)
	}
	// A connection saved without a device identity asks for a new pairing.
	if err := m.store.Save(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Test(t.Context(), c); !errors.Is(err, errNeedsPairing) {
		t.Fatalf("test without identity: %v", err)
	}
	if _, err := m.Pair(t.Context(), shellport.RemoteConnectionDraft{Connection: remoteconn.Connection{ID: "ssh", Name: "SSH", Kind: remoteconn.KindSSH, Host: "h"}}); err == nil {
		t.Fatal("SSH connection paired")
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

func TestRemoteBackendSSHConfigAliasesAreLiteral(t *testing.T) {
	hosts, err := readSSHConfigHosts(t.Context(), strings.NewReader("Host prod work *.internal !excluded # comment\nHost=prod more\nHost -oProxyCommand=x\n Match host ignored\n"))
	if err != nil || strings.Join(hosts, ",") != "prod,work,more" {
		t.Fatalf("hosts=%v err=%v", hosts, err)
	}
}
