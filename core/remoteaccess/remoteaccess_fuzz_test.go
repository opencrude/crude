package remoteaccess

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"crude/core/coreprotocol"
	"crude/core/remotelink"
)

// remoteFuzzIdentities are fixed devices; making an ML-DSA key per input
// would leave the fuzzer little time for anything else.
var remoteFuzzIdentities = sync.OnceValue(func() []remotelink.PublicIdentity {
	out := make([]remotelink.PublicIdentity, 3)
	for i := range out {
		seed := make([]byte, remotelink.SeedSize)
		seed[0] = byte(i + 1)
		id, err := remotelink.IdentityFromSeed(seed)
		if err != nil {
			panic(err)
		}
		out[i] = id.Public()
	}
	return out
})

// remoteFuzzDevice is the model's own record. The model predicts every answer
// from the actions alone and never reads the authority's registry.
type remoteFuzzDevice struct {
	name    string
	revoked bool
}

// FuzzCoreRemoteAuthority runs random sequences of owner, device and restart
// actions and checks each answer and the stored state against a model.
func FuzzCoreRemoteAuthority(f *testing.F) {
	for _, seed := range [][]byte{
		{},
		{4, 0, 8, 1, 2, 0, 3, 0, 1, 0, 2, 0, 7, 2, 0},                         // pair, use, revoke, restart
		{4, 6, 30, 8, 1, 6, 31, 9, 1},                                         // window expiry and refusal
		{5, 4, 2, 0, 5, 3, 0, 4, 0, 1},                                        // disabled access
		{4, 9, 0, 9, 1, 9, 2, 9, 0, 9, 1, 9, 2, 9, 0, 9, 1, 9, 2, 6, 6, 9, 0}, // rate limit
		{4, 8, 0, 8, 1, 7, 8, 1, 2, 1},                                        // one window admits one device
	} {
		f.Add(seed)
	}
	identities := remoteFuzzIdentities()
	f.Fuzz(func(t *testing.T, actions []byte) {
		if len(actions) > 96 {
			actions = actions[:96]
		}
		dir := t.TempDir()
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
		clock := newRemoteClock()
		config := remoteTestConfig()
		open := func() *Authority {
			s, err := Open(dir, Options{Config: config, Now: clock.Now})
			if err != nil {
				t.Fatal(err)
			}
			s.Publish(remoteTestURL, nil)
			return s
		}
		s := open()
		fingerprint := s.Fingerprint()

		devices := map[int]*remoteFuzzDevice{}
		var windowEnd time.Time
		var attempts []time.Time
		windowOpen := func() bool { return config.Enabled && !windowEnd.IsZero() && clock.Now().Before(windowEnd) }
		admitted := func(k int) bool { d := devices[k]; return config.Enabled && d != nil && !d.revoked }

		next := func(i *int) int {
			if *i >= len(actions) {
				return 0
			}
			v := int(actions[*i])
			*i++
			return v
		}
		for i := 0; i < len(actions); {
			op := next(&i) % 10
			switch op {
			case 0: // the handshake stores a device that both people approved
				k := next(&i) % len(identities)
				if _, err := s.Register(t.Context(), identities[k], "device"); err != nil {
					t.Fatal(err)
				}
				devices[k] = &remoteFuzzDevice{name: "device"}
				windowEnd = time.Time{}
			case 1: // the owner removes a device
				k := next(&i) % len(identities)
				err := s.Revoke(t.Context(), identities[k].DeviceID())
				if d := devices[k]; d != nil {
					if err != nil {
						t.Fatalf("revoke: %v", err)
					}
					d.revoked = true
				} else if !errors.Is(err, ErrCredential) {
					t.Fatalf("revoked an unknown device: %v", err)
				}
			case 2: // a device connects
				k := next(&i) % len(identities)
				id, err := s.Device(t.Context(), identities[k])
				if admitted(k) != (err == nil) || (err == nil && id != identities[k].DeviceID()) {
					t.Fatalf("device %d admitted=%v err=%v", k, admitted(k), err)
				}
			case 3: // a retained session is checked again
				k := next(&i) % len(identities)
				err := s.CheckDevice(t.Context(), identities[k].DeviceID())
				if admitted(k) != (err == nil) {
					t.Fatalf("check %d admitted=%v err=%v", k, admitted(k), err)
				}
			case 4: // the owner opens or extends the window
				_, err := s.OpenPairing(t.Context())
				if config.Enabled != (err == nil) {
					t.Fatalf("open pairing enabled=%v err=%v", config.Enabled, err)
				}
				if err == nil {
					windowEnd = clock.Now().Add(pairingLifetime)
				}
			case 5: // the owner turns access off or on
				config.Enabled = !config.Enabled
				if err := s.Configure(config); err != nil {
					t.Fatal(err)
				}
				if !config.Enabled {
					windowEnd = time.Time{}
				}
			case 6: // time passes
				clock.Advance(time.Duration(next(&i)) * 10 * time.Second)
			case 7: // the core restarts; the window does not survive
				s = open()
				windowEnd = time.Time{}
				if s.Fingerprint() != fingerprint {
					t.Fatal("restart changed the core identity")
				}
			case 8, 9: // a device asks to pair and the owner answers
				k := next(&i) % len(identities)
				accept := op == 8
				now := clock.Now()
				attempts = slices.DeleteFunc(attempts, func(at time.Time) bool { return now.Sub(at) >= time.Minute })
				if !windowOpen() {
					if _, err := s.Pair(t.Context(), remotelink.PairRequest{Identity: identities[k], Name: "device"}); !errors.Is(err, ErrPairingClosed) {
						t.Fatalf("closed window answered %v", err)
					}
					break
				}
				if len(attempts) >= attemptsPerMinute {
					if _, err := s.Pair(t.Context(), remotelink.PairRequest{Identity: identities[k], Name: "device"}); !errors.Is(err, ErrPairingLimit) {
						t.Fatalf("limit answered %v", err)
					}
					break
				}
				attempts = append(attempts, now)
				id, done := remotePairAsync(t, t.Context(), s, identities[k], "device")
				if err := s.Decide(t.Context(), id, accept); err != nil {
					t.Fatal(err)
				}
				if r := remoteAwait(t, done); r.ok != accept || r.err != nil {
					t.Fatalf("decision %v answered %v %v", accept, r.ok, r.err)
				}
			}
			remoteFuzzCheck(t, s, identities, devices, windowOpen())
		}
		// The stored state survives a restart unchanged.
		s = open()
		remoteFuzzCheck(t, s, identities, devices, false)
	})
}

func remoteFuzzCheck(t *testing.T, s *Authority, identities []remotelink.PublicIdentity, devices map[int]*remoteFuzzDevice, windowOpen bool) {
	t.Helper()
	if s.PairingOpen() != windowOpen {
		t.Fatalf("window open=%v, model %v", s.PairingOpen(), windowOpen)
	}
	v, err := s.View(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if v.Pairing.Open != windowOpen || len(v.Pairing.Requests) != 0 {
		t.Fatalf("view pairing %+v, model open %v", v.Pairing, windowOpen)
	}
	if len(v.Devices) != len(devices) {
		t.Fatalf("view has %d devices, model %d", len(v.Devices), len(devices))
	}
	for k, d := range devices {
		i := slices.IndexFunc(v.Devices, func(r coreprotocol.RemoteDevice) bool { return r.ID == identities[k].DeviceID() })
		if i < 0 {
			t.Fatalf("device %d missing", k)
		}
		got := v.Devices[i]
		if got.Name != d.name || got.Fingerprint != identities[k].Fingerprint() || got.RevokedAt.IsZero() == d.revoked {
			t.Fatalf("device %d is %+v, model %+v", k, got, *d)
		}
	}
}

// FuzzCoreRemoteRegistry opens arbitrary registry bytes. Open either refuses
// them or yields an authority whose answers stay consistent.
func FuzzCoreRemoteRegistry(f *testing.F) {
	f.Add([]byte(`{"version":2,"devices":[],"audit":[]}`))
	f.Add([]byte(`{"version":1,"devices":[{"view":{"id":"a"}}],"audit":[]}`))
	f.Add([]byte(`{"version":2,"devices":[{"view":{"id":"x","name":"n","fingerprint":"f"},"identity":"AAAA"}],"audit":[]}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"version":2,"devices":null,"audit":[{"at":"bad"}]}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "devices.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		s, err := Open(dir, Options{Config: remoteTestConfig()})
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		v, err := s.View(ctx)
		if err != nil {
			t.Fatalf("opened registry cannot be read: %v", err)
		}
		for _, d := range v.Devices {
			if d.ID == "" || d.Fingerprint == "" {
				t.Fatalf("device without identity: %+v", d)
			}
		}
		device := remoteFuzzIdentities()[0]
		if _, err := s.Register(ctx, device, "fuzz"); err != nil && len(v.Devices) < maxDevices {
			t.Fatalf("opened registry refused a device: %v", err)
		}
		if _, err := Open(dir, Options{Config: remoteTestConfig()}); err != nil {
			t.Fatalf("written registry does not open again: %v", err)
		}
	})
}
