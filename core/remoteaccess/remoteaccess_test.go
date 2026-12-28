package remoteaccess

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/core/coreprotocol"
	"crude/core/remotelink"
)

const remoteTestURL = "http://127.0.0.1:7340"

func remotePrivateTestDir(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func remoteTestConfig() coreprotocol.RemoteAccessConfig {
	return coreprotocol.RemoteAccessConfig{Enabled: true, ListenAddress: "127.0.0.1:7340"}
}

// remoteClock is a settable clock for window and rate-limit expiry.
type remoteClock struct {
	mu  sync.Mutex
	now time.Time
}

func newRemoteClock() *remoteClock { return &remoteClock{now: time.Unix(1800000000, 0).UTC()} }

func (c *remoteClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *remoteClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func remoteIdentity(t testing.TB) remotelink.PublicIdentity {
	t.Helper()
	id, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return id.Public()
}

func remoteTestSAS() remotelink.SAS {
	var sas remotelink.SAS
	for i := range sas {
		sas[i] = remotelink.Emoji{Symbol: string(rune(0x1F600 + i)), Name: "face " + string(rune('a'+i))}
	}
	return sas
}

type remotePairResult struct {
	ok  bool
	err error
}

// remotePairAsync starts one device's request and returns once the owner can
// see it, with the request's ID and a channel for the device's answer.
func remotePairAsync(t *testing.T, ctx context.Context, s *Authority, identity remotelink.PublicIdentity, name string) (string, <-chan remotePairResult) {
	t.Helper()
	before, err := s.View(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan remotePairResult, 1)
	go func() {
		ok, err := s.Pair(ctx, remotelink.PairRequest{Identity: identity, Name: name, SAS: remoteTestSAS()})
		done <- remotePairResult{ok, err}
	}()
	revision := before.Revision
	for {
		wctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		v, err := s.Watch(wctx, revision)
		cancel()
		if err != nil {
			select {
			case r := <-done:
				t.Fatalf("request ended before the owner saw it: %v %v", r.ok, r.err)
			default:
			}
			t.Fatal(err)
		}
		revision = v.Revision
		for _, r := range v.Pairing.Requests {
			if r.Fingerprint == identity.Fingerprint() {
				return r.ID, done
			}
		}
		select {
		case r := <-done:
			t.Fatalf("request ended before the owner saw it: %v %v", r.ok, r.err)
		default:
		}
	}
}

func remoteAwait(t *testing.T, done <-chan remotePairResult) remotePairResult {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("pairing request did not end")
		return remotePairResult{}
	}
}

func remoteOpen(t *testing.T, dir string, clock *remoteClock, audit func(AuditEvent)) *Authority {
	t.Helper()
	s, err := Open(dir, Options{Config: remoteTestConfig(), Now: clock.Now, Audit: audit})
	if err != nil {
		t.Fatal(err)
	}
	s.Publish(remoteTestURL, nil)
	return s
}

func TestRemoteIdentityPersistsAndAgrees(t *testing.T) {
	dir := remotePrivateTestDir(t)
	var wg sync.WaitGroup
	prints := make([]string, 4)
	for i := range prints {
		wg.Go(func() {
			s, err := Open(dir, Options{Config: remoteTestConfig()})
			if err != nil {
				t.Error(err)
				return
			}
			prints[i] = s.Fingerprint()
		})
	}
	wg.Wait()
	for _, p := range prints[1:] {
		if p != prints[0] || p == "" {
			t.Fatalf("concurrent first opens made different identities: %q", prints)
		}
	}
	s, err := Open(dir, Options{Config: remoteTestConfig()})
	if err != nil || s.Fingerprint() != prints[0] || s.Identity().Public().Fingerprint() != prints[0] {
		t.Fatalf("identity changed on restart: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "link-identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "link-identity.json")); runtime.GOOS != "windows" && fi.Mode().Perm() != 0600 {
		t.Fatalf("identity file mode %v", fi.Mode().Perm())
	}
	if err := os.WriteFile(filepath.Join(dir, "link-identity.json"), []byte(`{"version":1,"seed":"short"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, Options{Config: remoteTestConfig()}); err == nil {
		t.Fatal("a broken identity was replaced silently")
	}
	if err := os.WriteFile(filepath.Join(dir, "link-identity.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir, Options{Config: coreprotocol.RemoteAccessConfig{Enabled: true}}); err == nil {
		t.Fatal("opened with an invalid config")
	}
}

func TestRemotePairRegisterRevokeDurable(t *testing.T) {
	dir := remotePrivateTestDir(t)
	clock := newRemoteClock()
	var mu sync.Mutex
	var events []string
	audit := func(e AuditEvent) {
		mu.Lock()
		defer mu.Unlock()
		if e.At.IsZero() {
			t.Error("audit event without time")
		}
		events = append(events, e.Kind)
	}
	s := remoteOpen(t, dir, clock, audit)
	if s.GracePeriod() != DefaultGrace {
		t.Fatalf("default grace %v", s.GracePeriod())
	}
	v, err := s.View(t.Context())
	if err != nil || v.URL != remoteTestURL+"#pair="+s.Fingerprint() || v.Pairing.Open || len(v.Devices) != 0 {
		t.Fatalf("fresh view %+v %v", v, err)
	}
	if s.PairingOpen() {
		t.Fatal("pairing open before the owner opened it")
	}
	device := remoteIdentity(t)
	if _, err := s.Pair(t.Context(), remotelink.PairRequest{Identity: device, Name: "phone"}); !errors.Is(err, ErrPairingClosed) {
		t.Fatalf("closed window took a request: %v", err)
	}
	pairing, err := s.OpenPairing(t.Context())
	if err != nil || !pairing.Open || !pairing.ExpiresAt.Equal(clock.Now().Add(pairingLifetime)) || !s.PairingOpen() {
		t.Fatalf("open pairing %+v %v", pairing, err)
	}
	id, done := remotePairAsync(t, t.Context(), s, device, "phone")
	v, _ = s.View(t.Context())
	request := v.Pairing.Requests[0]
	if request.Name != "phone" || len(request.Emoji) != remotelink.SASLength || len(request.EmojiNames) != remotelink.SASLength || strings.Join(request.Emoji, " ") != remoteTestSAS().Symbols() {
		t.Fatalf("owner sees %+v", request)
	}
	if err := s.Decide(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	if r := remoteAwait(t, done); !r.ok || r.err != nil {
		t.Fatalf("approved request answered %v %v", r.ok, r.err)
	}
	if err := s.Decide(t.Context(), id, true); !errors.Is(err, ErrNoRequest) {
		t.Fatalf("decided twice: %v", err)
	}
	deviceID, err := s.Register(t.Context(), device, "phone")
	if err != nil || deviceID != device.DeviceID() {
		t.Fatalf("register %q %v", deviceID, err)
	}
	if s.PairingOpen() {
		t.Fatal("one window admitted more than one device")
	}
	clock.Advance(time.Minute)
	if got, err := s.Device(t.Context(), device); err != nil || got != deviceID {
		t.Fatalf("paired device refused: %v", err)
	}
	if err := s.CheckDevice(t.Context(), deviceID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Device(t.Context(), remoteIdentity(t)); !errors.Is(err, ErrCredential) {
		t.Fatalf("unknown device admitted: %v", err)
	}

	// A restart keeps the device, its last-seen time and the identity.
	s = remoteOpen(t, dir, clock, audit)
	v, err = s.View(t.Context())
	if err != nil || len(v.Devices) != 1 {
		t.Fatalf("restart lost the device: %+v %v", v, err)
	}
	d := v.Devices[0]
	if d.ID != deviceID || d.Name != "phone" || d.Fingerprint != device.Fingerprint() || !d.LastSeen.Equal(clock.Now()) || !d.RevokedAt.IsZero() {
		t.Fatalf("stored device %+v", d)
	}
	encoded, _ := json.Marshal(v)
	if strings.Contains(string(encoded), base64.StdEncoding.EncodeToString(device.Bytes())) {
		t.Fatal("view carries key material")
	}

	if err := s.Revoke(t.Context(), deviceID); err != nil {
		t.Fatal(err)
	}
	if err := s.Revoke(t.Context(), deviceID); err != nil {
		t.Fatalf("second revoke: %v", err)
	}
	if err := s.Revoke(t.Context(), "nobody"); !errors.Is(err, ErrCredential) {
		t.Fatalf("revoked an unknown device: %v", err)
	}
	if _, err := s.Device(t.Context(), device); !errors.Is(err, ErrCredential) {
		t.Fatalf("revoked device admitted: %v", err)
	}
	if err := s.CheckDevice(t.Context(), deviceID); !errors.Is(err, ErrCredential) {
		t.Fatalf("revoked device passed the live check: %v", err)
	}
	s = remoteOpen(t, dir, clock, audit)
	if _, err := s.Device(t.Context(), device); !errors.Is(err, ErrCredential) {
		t.Fatalf("restart revived a revoked device: %v", err)
	}

	// Pairing the same device again is a new decision by the owner.
	if _, err := s.Register(t.Context(), device, "phone again"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Device(t.Context(), device); err != nil {
		t.Fatalf("paired again but refused: %v", err)
	}
	v, _ = s.View(t.Context())
	if len(v.Devices) != 1 || v.Devices[0].Name != "phone again" {
		t.Fatalf("pairing again duplicated the device: %+v", v.Devices)
	}

	if err := s.Configure(coreprotocol.RemoteAccessConfig{ListenAddress: "127.0.0.1:7340", GracePeriod: time.Hour}); err != nil {
		t.Fatal(err)
	}
	if s.GracePeriod() != time.Hour {
		t.Fatalf("configured grace %v", s.GracePeriod())
	}
	if _, err := s.Device(t.Context(), device); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled access admitted a device: %v", err)
	}
	if err := s.CheckDevice(t.Context(), deviceID); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled access kept a session: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"device_paired", "device_revoked", "device_paired"}
	if strings.Join(events, ",") != strings.Join(want, ",") {
		t.Fatalf("audit %v, want %v", events, want)
	}
}

func TestRemotePairingWindow(t *testing.T) {
	clock := newRemoteClock()
	s, err := Open(remotePrivateTestDir(t), Options{Config: coreprotocol.RemoteAccessConfig{ListenAddress: "127.0.0.1:7340"}, Now: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenPairing(t.Context()); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled access opened pairing: %v", err)
	}
	if err := s.Configure(remoteTestConfig()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenPairing(t.Context()); err == nil {
		t.Fatal("pairing opened before the service listened")
	}
	s.Publish("", errors.New("raw socket detail"))
	if v, _ := s.View(t.Context()); v.URL != "" || v.ListenError == "" || strings.Contains(v.ListenError, "raw") {
		t.Fatalf("listen failure view %+v", v)
	}
	s.Publish(remoteTestURL, nil)
	if _, err := s.OpenPairing(t.Context()); err != nil {
		t.Fatal(err)
	}

	// The owner's refusal ends one request and leaves the window open.
	id, done := remotePairAsync(t, t.Context(), s, remoteIdentity(t), "tablet")
	if err := s.Decide(t.Context(), id, false); err != nil {
		t.Fatal(err)
	}
	if r := remoteAwait(t, done); r.ok || r.err != nil {
		t.Fatalf("refused request answered %v %v", r.ok, r.err)
	}
	if !s.PairingOpen() {
		t.Fatal("a refusal closed the window")
	}

	// A device that gives up leaves no request behind.
	ctx, cancel := context.WithCancel(t.Context())
	_, done = remotePairAsync(t, ctx, s, remoteIdentity(t), "gone")
	cancel()
	if r := remoteAwait(t, done); r.ok || !errors.Is(r.err, context.Canceled) {
		t.Fatalf("cancelled request answered %v %v", r.ok, r.err)
	}
	if v, _ := s.View(t.Context()); len(v.Pairing.Requests) != 0 {
		t.Fatalf("cancelled request stayed: %+v", v.Pairing.Requests)
	}

	// Closing the window refuses waiting devices with a typed reason.
	_, done = remotePairAsync(t, t.Context(), s, remoteIdentity(t), "waiting")
	s.ClosePairing()
	r := remoteAwait(t, done)
	var refused *remotelink.RefusedError
	if r.ok || !errors.As(r.err, &refused) || refused.Code != remotelink.CodePairingClosed {
		t.Fatalf("closed window answered %v %v", r.ok, r.err)
	}

	// Opening again extends the window; the clock ends it.
	if _, err := s.OpenPairing(t.Context()); err != nil {
		t.Fatal(err)
	}
	clock.Advance(4 * time.Minute)
	extended, err := s.OpenPairing(t.Context())
	if err != nil || !extended.ExpiresAt.Equal(clock.Now().Add(pairingLifetime)) {
		t.Fatalf("extend %+v %v", extended, err)
	}
	clock.Advance(pairingLifetime)
	if s.PairingOpen() {
		t.Fatal("window outlived its five minutes")
	}
	if v, _ := s.View(t.Context()); v.Pairing.Open {
		t.Fatal("view shows an expired window")
	}
	if _, err := s.Pair(t.Context(), remotelink.PairRequest{Identity: remoteIdentity(t), Name: "late"}); !errors.Is(err, ErrPairingClosed) {
		t.Fatalf("expired window took a request: %v", err)
	}

	// Disabling access and withdrawing the listener both close the window.
	for _, end := range []func(){
		func() {
			if err := s.Configure(coreprotocol.RemoteAccessConfig{ListenAddress: "127.0.0.1:7340"}); err != nil {
				t.Fatal(err)
			}
		},
		func() { s.Publish("", nil) },
	} {
		if err := s.Configure(remoteTestConfig()); err != nil {
			t.Fatal(err)
		}
		s.Publish(remoteTestURL, nil)
		if _, err := s.OpenPairing(t.Context()); err != nil {
			t.Fatal(err)
		}
		_, done = remotePairAsync(t, t.Context(), s, remoteIdentity(t), "cut off")
		end()
		if r := remoteAwait(t, done); r.ok || !errors.Is(r.err, ErrPairingClosed) {
			t.Fatalf("ended window answered %v %v", r.ok, r.err)
		}
		if s.PairingOpen() {
			t.Fatal("window stayed open")
		}
	}
}

func TestRemotePairingLimits(t *testing.T) {
	clock := newRemoteClock()
	s := remoteOpen(t, remotePrivateTestDir(t), clock, nil)
	if _, err := s.OpenPairing(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "   ", "tab\tname", strings.Repeat("x", 65), "bad\xffutf8"} {
		if _, err := s.Pair(t.Context(), remotelink.PairRequest{Identity: remoteIdentity(t), Name: name}); !errors.Is(err, ErrDeviceName) {
			t.Fatalf("name %q: %v", name, err)
		}
	}
	// At most four requests wait at once.
	ids := make([]string, 0, maxRequests)
	for range maxRequests {
		id, _ := remotePairAsync(t, t.Context(), s, remoteIdentity(t), "waiting")
		ids = append(ids, id)
	}
	_, err := s.Pair(t.Context(), remotelink.PairRequest{Identity: remoteIdentity(t), Name: "fifth"})
	var refused *remotelink.RefusedError
	if !errors.As(err, &refused) || refused.Code != remotelink.CodeBusy {
		t.Fatalf("fifth waiting request: %v", err)
	}
	for _, id := range ids {
		if err := s.Decide(t.Context(), id, false); err != nil {
			t.Fatal(err)
		}
	}
	// Ten requests a minute; refused ones still count.
	for range attemptsPerMinute - maxRequests {
		id, done := remotePairAsync(t, t.Context(), s, remoteIdentity(t), "spam")
		if err := s.Decide(t.Context(), id, false); err != nil {
			t.Fatal(err)
		}
		remoteAwait(t, done)
	}
	if _, err := s.Pair(t.Context(), remotelink.PairRequest{Identity: remoteIdentity(t), Name: "limited"}); !errors.Is(err, ErrPairingLimit) {
		t.Fatalf("rate limit missing: %v", err)
	}
	clock.Advance(time.Minute)
	if _, err := s.OpenPairing(t.Context()); err != nil {
		t.Fatal(err)
	}
	id, done := remotePairAsync(t, t.Context(), s, remoteIdentity(t), "after a minute")
	if err := s.Decide(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	if r := remoteAwait(t, done); !r.ok {
		t.Fatalf("request after the limit: %v", r.err)
	}
}

func TestRemoteRegistryMigration(t *testing.T) {
	dir := remotePrivateTestDir(t)
	old := []byte(`{"version":1,"devices":[{"view":{"id":"a","name":"old phone"},"token_hash":"x"}],"audit":[{"at":"2026-01-01T00:00:00Z","kind":"device_paired","device_id":"a"}]}`)
	files := map[string][]byte{"devices.json": old, "core-cert.pem": []byte("cert"), "core-key.pem": []byte("key"), "core-identity.lock": nil}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var events []string
	clock := newRemoteClock()
	s, err := Open(dir, Options{Config: remoteTestConfig(), Now: clock.Now, Audit: func(e AuditEvent) { events = append(events, e.Kind) }})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(filepath.Join(dir, "devices.v1.json"))
	if err != nil || string(backup) != string(old) {
		t.Fatalf("backup %q %v", backup, err)
	}
	for _, name := range []string{"core-cert.pem", "core-key.pem", "core-identity.lock"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s stayed: %v", name, err)
		}
	}
	if v, err := s.View(t.Context()); err != nil || len(v.Devices) != 0 {
		t.Fatalf("migrated view %+v %v", v, err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "devices.json"))
	var r registry
	if err := json.Unmarshal(raw, &r); err != nil || r.Version != registryVersion || len(r.Audit) != 2 || r.Audit[1].Kind != "devices_need_pairing" {
		t.Fatalf("migrated registry %s %v", raw, err)
	}
	if strings.Join(events, ",") != "devices_need_pairing" {
		t.Fatalf("audit %v", events)
	}
	if _, err := Open(dir, Options{Config: remoteTestConfig(), Audit: func(e AuditEvent) { events = append(events, e.Kind) }}); err != nil || len(events) != 1 {
		t.Fatalf("second open migrated again: %v %v", events, err)
	}

	for name, data := range map[string]string{
		"newer":   `{"version":3,"devices":[]}`,
		"garbage": `not json`,
		"forged":  `{"version":2,"devices":[{"view":{"id":"x","name":"n","fingerprint":"f"},"identity":"AAAA"}],"audit":[]}`,
	} {
		dir := remotePrivateTestDir(t)
		if err := os.WriteFile(filepath.Join(dir, "devices.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(dir, Options{Config: remoteTestConfig()}); err == nil {
			t.Errorf("%s registry opened", name)
		}
	}
}

func TestRemoteRegistryRefusesDuplicateAndRenamedDevices(t *testing.T) {
	dir := remotePrivateTestDir(t)
	s := remoteOpen(t, dir, newRemoteClock(), nil)
	device := remoteIdentity(t)
	if _, err := s.Register(t.Context(), device, "phone"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "devices.json")
	raw, _ := os.ReadFile(path)
	var r registry
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(r *registry){
		"duplicate":  func(r *registry) { r.Devices = append(r.Devices, r.Devices[0]) },
		"wrong id":   func(r *registry) { r.Devices[0].View.ID = "other" },
		"wrong name": func(r *registry) { r.Devices[0].View.Name = " " },
	} {
		next := r
		next.Devices = append([]storedDevice(nil), r.Devices...)
		change(&next)
		data, _ := json.Marshal(next)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.View(t.Context()); err == nil {
			t.Errorf("%s registry accepted", name)
		}
	}
}

func TestRemoteRegistryWriteFailureChangesNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("owner-only file modes are a Unix check")
	}
	dir := remotePrivateTestDir(t)
	s := remoteOpen(t, dir, newRemoteClock(), nil)
	if _, err := s.Register(t.Context(), remoteIdentity(t), "first"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "devices.json")
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenPairing(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Register(t.Context(), remoteIdentity(t), "must not commit"); err == nil {
		t.Fatal("unsafe registry stored a device")
	}
	if !s.PairingOpen() {
		t.Fatal("a failed write used up the window")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	v, err := s.View(t.Context())
	if err != nil || len(v.Devices) != 1 {
		t.Fatalf("failed write changed the registry: %+v %v", v.Devices, err)
	}
}

func TestRemoteWatch(t *testing.T) {
	s := remoteOpen(t, remotePrivateTestDir(t), newRemoteClock(), nil)
	v, err := s.View(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.Watch(ctx, v.Revision); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unchanged watch returned: %v", err)
	}
	got := make(chan coreprotocol.RemoteAccessView, 1)
	go func() {
		next, err := s.Watch(t.Context(), v.Revision)
		if err != nil {
			t.Error(err)
		}
		got <- next
	}()
	if _, err := s.OpenPairing(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case next := <-got:
		if next.Revision == v.Revision || !next.Pairing.Open {
			t.Fatalf("watch saw %+v", next)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("watch missed the change")
	}
	if next, err := s.Watch(t.Context(), 0); err != nil || next.Revision == 0 {
		t.Fatalf("stale revision did not return at once: %v", err)
	}
}

func TestRemoteConfigValidation(t *testing.T) {
	for _, c := range []coreprotocol.RemoteAccessConfig{
		{Enabled: true},
		{GracePeriod: -1},
		{GracePeriod: 25 * time.Hour},
		{ListenAddress: "bad"},
		{ListenAddress: "host:99999"},
		{ListenAddress: "host:"},
		{ListenAddress: "127.0.0.1:7340", PublicURL: "ftp://example.com"},
		{ListenAddress: "127.0.0.1:7340", CertificateFile: "cert.pem"},
		{ListenAddress: "127.0.0.1:7340", KeyFile: "key.pem"},
	} {
		if ValidateConfig(c) == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	for _, c := range []coreprotocol.RemoteAccessConfig{
		{},
		{Enabled: true, ListenAddress: "127.0.0.1:7340", GracePeriod: 24 * time.Hour},
		{Enabled: true, ListenAddress: "[::1]:https", PublicURL: "https://host.tailnet.ts.net/crude/", CertificateFile: "c", KeyFile: "k"},
	} {
		if err := ValidateConfig(c); err != nil {
			t.Errorf("refused %+v: %v", c, err)
		}
	}
}

func TestRemoteParsePublicURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://host.example":          "https://host.example",
		"https://host.example/":         "https://host.example",
		"http://host.example:8080/a/b/": "http://host.example:8080/a/b",
	} {
		u, err := ParsePublicURL(raw)
		if err != nil || u.String() != want {
			t.Errorf("%q → %v %v, want %q", raw, u, err, want)
		}
	}
	for _, raw := range []string{"", "host.example", "ws://host.example", "https://user:pw@host.example", "https://host.example/?q=1", "https://host.example/#pair=x", "https:opaque", "https://"} {
		if _, err := ParsePublicURL(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}
