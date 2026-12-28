// Package remoteaccess owns the core's link identity, its paired devices and
// the owner's pairing window. It is the remotelink.Host of the core.
package remoteaccess

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"crude/core/coreprotocol"
	"crude/core/remoteconn"
	"crude/core/remotelink"
	"crude/internal/network"
	"crude/types/usertext"
	"crude/workspace/fileio"
)

// Admission errors.
var (
	ErrDisabled   = errors.New("core: remote access is disabled")
	ErrCredential = errors.New("core: unknown or revoked device")
	// ErrPairingClosed and ErrPairingLimit reach the device as typed
	// refusals, so it can say why pairing stopped.
	ErrPairingClosed = &remotelink.RefusedError{Code: remotelink.CodePairingClosed, Message: "the pairing window closed; open it again on the core"}
	ErrPairingLimit  = &remotelink.RefusedError{Code: remotelink.CodeBusy, Message: "too many pairing requests; wait a minute"}
	ErrDeviceName    = errors.New("core: the device name must be 1 to 64 bytes of text")
	ErrNoRequest     = errors.New("core: the pairing request ended")
)

// errRefused is the owner's "no"; Pair reports it as a plain refusal.
var errRefused = errors.New("core: the owner refused the device")

// DefaultGrace is the retained network-session lifetime after losing a carrier.
const DefaultGrace = 15 * time.Minute

const (
	// pairingLifetime is how long one opened window accepts requests.
	pairingLifetime = 5 * time.Minute
	maxDevices      = 256
	maxRequests     = 4
	// attemptsPerMinute bounds requests that a person must read and refuse.
	attemptsPerMinute = 10
)

// Options supplies admission settings, clock and redacted audit delivery.
type Options struct {
	Config coreprotocol.RemoteAccessConfig
	// Now is for deterministic expiry tests. Production uses time.Now.
	Now func() time.Time
	// Audit receives redacted events after durable commit, outside service locks.
	Audit func(AuditEvent)
}

// AuditEvent describes a durable device change without key material.
type AuditEvent struct {
	At       time.Time `json:"at"`
	Kind     string    `json:"kind"`
	DeviceID string    `json:"device_id,omitempty"`
}

type storedDevice struct {
	View coreprotocol.RemoteDevice `json:"view"`
	// Identity is the device's public link identity, base64.
	Identity string `json:"identity"`
}

type registry struct {
	Version int            `json:"version"`
	Devices []storedDevice `json:"devices"`
	Audit   []AuditEvent   `json:"audit"`
}

const registryVersion = 2

type request struct {
	view coreprotocol.RemotePairingRequest
	// answer is nil for approval, or why the request ended.
	answer chan error
}

// Authority is host-owned admission, not a listener or a config owner. Call
// its administrative methods only from host-local authenticated commands.
type Authority struct {
	stores            systemStores
	mu                sync.Mutex
	file              *remoteconn.PrivateFile
	identity          *remotelink.Identity
	config            coreprotocol.RemoteAccessConfig
	url               string
	additionalURLs    []string
	certificateSHA256 string
	listenErr         string
	now               func() time.Time
	audit             func(AuditEvent)

	windowEnd   time.Time
	windowOwner coreprotocol.Owner // zero for the independent Settings window
	timer       *time.Timer
	requests    []*request
	attempts    []time.Time

	revision uint64
	changed  chan struct{}
}

// ValidateConfig is shared with the application settings owner. Address
// changes require restarting the listener by that owner.
func ValidateConfig(c coreprotocol.RemoteAccessConfig) error {
	if c.GracePeriod < 0 || c.GracePeriod > 24*time.Hour {
		return errors.New("core: remote grace must be between zero and 24 hours")
	}
	if c.ListenAddress != "" {
		// Core callers can also supply a TCP service name for a single
		// endpoint. Application preferences always require a numeric port.
		address := c.ListenAddress
		if host, port, err := net.SplitHostPort(address); err == nil && port != "" {
			if number, err := net.LookupPort("tcp", port); err == nil {
				address = net.JoinHostPort(host, strconv.Itoa(number))
			}
		}
		if err := network.ValidateListenAddress(address); err != nil {
			return err
		}
	} else if c.Enabled {
		return errors.New("core: remote access requires a listen address")
	}
	if c.PublicURL != "" {
		if _, err := ParsePublicURL(c.PublicURL); err != nil {
			return err
		}
	}
	if c.CertificateID != "" && (c.CertificateFile != "" || c.KeyFile != "") {
		return errors.New("choose files or a system certificate, not both")
	}
	if (c.CertificateFile == "") != (c.KeyFile == "") {
		return errors.New("core: set both the certificate file and the key file, or neither")
	}
	return nil
}

// ParsePublicURL accepts an absolute http or https origin with an optional
// path prefix. Credentials, queries and fragments are refused.
func ParsePublicURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, errors.New("core: the public address must be an http or https URL without a query")
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	return u, nil
}

// Open opens the core's link identity and its private device registry.
func Open(dir string, opts Options) (*Authority, error) {
	if err := ValidateConfig(opts.Config); err != nil {
		return nil, err
	}
	identity, err := loadIdentity(filepath.Join(dir, "link-identity.json"))
	if err != nil {
		return nil, err
	}
	f, err := remoteconn.OpenPrivateFile(filepath.Join(dir, "devices.json"))
	if err != nil {
		return nil, err
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	s := &Authority{file: f, identity: identity, config: opts.Config, now: now, audit: opts.Audit, changed: make(chan struct{})}
	if err := s.updateFormat(dir); err != nil {
		return nil, err
	}
	return s, nil
}

// updateFormat moves a registry of bearer-token devices to the link format.
// Those devices hold no link identity, so each must pair again. The old file
// is kept beside the new one as the required backup, and the retired
// certificate identity of the old carriers is removed.
func (s *Authority) updateFormat(dir string) error {
	var event AuditEvent
	err := s.file.Update(context.Background(), func(raw []byte) ([]byte, error) {
		if raw == nil {
			return nil, nil
		}
		var head struct {
			Version int `json:"version"`
		}
		if json.Unmarshal(raw, &head) != nil {
			return nil, errors.New("core: invalid device registry")
		}
		if head.Version == registryVersion {
			_, err := decodeRegistry(raw)
			return nil, err
		}
		if head.Version != 1 {
			return nil, errors.New("core: device registry from a newer Crude")
		}
		var old struct {
			Audit []AuditEvent `json:"audit"`
		}
		if json.Unmarshal(raw, &old) != nil {
			return nil, errors.New("core: invalid device registry")
		}
		if err := fileio.WriteAtomicChecked(filepath.Join(dir, "devices.v1.json"), raw, 0600, nil); err != nil {
			return nil, err
		}
		next := registry{Version: registryVersion, Audit: old.Audit}
		event = AuditEvent{At: s.now(), Kind: "devices_need_pairing"}
		appendAudit(&next, event)
		return json.Marshal(next)
	})
	if err != nil {
		return err
	}
	if event.Kind != "" {
		for _, name := range []string{"core-cert.pem", "core-key.pem", "core-identity.lock"} {
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		s.emit(event)
	}
	return nil
}

type identityDocument struct {
	Version int    `json:"version"`
	Seed    string `json:"seed"`
}

// loadIdentity reads the core's link identity, creating it on first use under
// the file lock so that concurrent first starts agree on one identity.
func loadIdentity(path string) (*remotelink.Identity, error) {
	f, err := remoteconn.OpenPrivateFile(path)
	if err != nil {
		return nil, err
	}
	var identity *remotelink.Identity
	err = f.Update(context.Background(), func(raw []byte) ([]byte, error) {
		if raw != nil {
			var doc identityDocument
			if err := remoteconn.DecodeDocument(raw, &doc); err != nil || doc.Version != 1 {
				return nil, errors.New("core: invalid link identity")
			}
			seed, err := base64.StdEncoding.Strict().DecodeString(doc.Seed)
			if err != nil {
				return nil, errors.New("core: invalid link identity")
			}
			identity, err = remotelink.IdentityFromSeed(seed)
			return nil, err
		}
		created, err := remotelink.NewIdentity()
		if err != nil {
			return nil, err
		}
		identity = created
		return json.Marshal(identityDocument{Version: 1, Seed: base64.StdEncoding.EncodeToString(created.Seed())})
	})
	if err != nil {
		return nil, err
	}
	return identity, nil
}

// Identity is the core's private link identity, for remotelink.Accept.
func (s *Authority) Identity() *remotelink.Identity { return s.identity }

// Fingerprint identifies the core's public link identity.
func (s *Authority) Fingerprint() string { return s.identity.Public().Fingerprint() }

// Configure publishes committed policy. Disabling access closes the window.
func (s *Authority) Configure(c coreprotocol.RemoteAccessConfig) error {
	if err := ValidateConfig(c); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.config = c
	if !c.Enabled {
		s.closeWindowLocked()
	}
	s.bumpLocked()
	return nil
}

// Publish records the live listener: the address that devices open, or the
// reason that the service does not listen. An empty address withdraws it.
func (s *Authority) Publish(address string, listenErr error) {
	s.PublishEndpoint(address, "", listenErr)
}

// PublishEndpoint updates the live address and its local certificate together.
func (s *Authority) PublishEndpoint(address, certificateSHA256 string, listenErr error, additionalURLs ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.url = address
	s.additionalURLs = slices.Clone(additionalURLs)
	s.certificateSHA256 = certificateSHA256
	s.listenErr = ""
	if listenErr != nil {
		s.listenErr = usertext.ReasonOr(listenErr, "Crude cannot receive connections now. Turn remote access off, then on")
	}
	if address == "" {
		s.closeWindowLocked()
	}
	s.bumpLocked()
}

// GracePeriod reports the configured session grace or its product default.
func (s *Authority) GracePeriod() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.config.GracePeriod == 0 {
		return DefaultGrace
	}
	return s.config.GracePeriod
}

func (s *Authority) bumpLocked() {
	s.revision++
	close(s.changed)
	s.changed = make(chan struct{})
}

func decodeRegistry(raw []byte) (registry, error) {
	if raw == nil {
		return registry{Version: registryVersion}, nil
	}
	var r registry
	if err := remoteconn.DecodeDocument(raw, &r); err != nil {
		return r, err
	}
	if r.Version != registryVersion || len(r.Devices) > maxDevices || len(r.Audit) > 256 {
		return r, errors.New("core: invalid device registry")
	}
	seen := map[string]bool{}
	for _, d := range r.Devices {
		public, err := storedIdentity(d)
		if err != nil || !validName(d.View.Name) || d.View.ID != public.DeviceID() || d.View.Fingerprint != public.Fingerprint() || seen[d.View.ID] {
			return r, errors.New("core: invalid device registry")
		}
		seen[d.View.ID] = true
	}
	return r, nil
}

func storedIdentity(d storedDevice) (remotelink.PublicIdentity, error) {
	raw, err := base64.StdEncoding.Strict().DecodeString(d.Identity)
	if err != nil {
		return remotelink.PublicIdentity{}, err
	}
	return remotelink.ParsePublicIdentity(raw)
}

func validName(name string) bool {
	return len(name) > 0 && len(name) <= 256 && utf8.ValidString(name) && strings.TrimSpace(name) != "" && !strings.ContainsFunc(name, unicode.IsControl)
}

func appendAudit(r *registry, event AuditEvent) {
	r.Audit = append(r.Audit, event)
	if len(r.Audit) > 256 {
		r.Audit = r.Audit[len(r.Audit)-256:]
	}
}

func (s *Authority) emit(event AuditEvent) {
	if s.audit != nil {
		s.audit(event)
	}
}

// View returns current pairing and device facts without key material.
func (s *Authority) View(ctx context.Context) (coreprotocol.RemoteAccessView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewLocked(ctx)
}

func (s *Authority) viewLocked(ctx context.Context) (coreprotocol.RemoteAccessView, error) {
	v := coreprotocol.RemoteAccessView{Revision: s.revision, Config: s.config, Fingerprint: s.Fingerprint(), ListenError: s.listenErr}
	if s.url != "" {
		v.URL = s.url + "#pair=" + v.Fingerprint
		v.CertificateSHA256 = s.certificateSHA256
		v.AdditionalURLs = slices.Clone(s.additionalURLs)
	}
	if s.windowOpenLocked() {
		v.Pairing = coreprotocol.RemotePairing{Open: true, ExpiresAt: s.windowEnd}
		for _, r := range s.requests {
			v.Pairing.Requests = append(v.Pairing.Requests, r.view)
		}
	}
	err := s.file.Update(ctx, func(raw []byte) ([]byte, error) {
		r, err := decodeRegistry(raw)
		if err != nil {
			return nil, err
		}
		for _, d := range r.Devices {
			v.Devices = append(v.Devices, d.View)
		}
		return nil, nil
	})
	return v, err
}

// Watch returns the view once its revision differs from revision, or when
// ctx ends.
func (s *Authority) Watch(ctx context.Context, revision uint64) (coreprotocol.RemoteAccessView, error) {
	for {
		s.mu.Lock()
		if s.revision != revision {
			defer s.mu.Unlock()
			return s.viewLocked(ctx)
		}
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return coreprotocol.RemoteAccessView{}, ctx.Err()
		}
	}
}

func (s *Authority) windowOpenLocked() bool {
	return !s.windowEnd.IsZero() && s.now().Before(s.windowEnd)
}

// OpenPairing opens the window for five minutes, or extends an open one.
// One window admits at most one device.
func (s *Authority) OpenPairing(ctx context.Context) (coreprotocol.RemotePairing, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openPairingLocked(ctx, coreprotocol.Owner{})
}

// ShowPairing opens one inline window, or presents an existing one without
// extending its deadline or claiming another local shell's request.
func (s *Authority) ShowPairing(ctx context.Context, owner coreprotocol.Owner) (coreprotocol.RemoteAccessView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, err := s.viewLocked(ctx)
	if err == nil && v.Config.Enabled && v.URL != "" && v.ListenError == "" && !v.Pairing.Open {
		v.Pairing, err = s.openPairingLocked(ctx, owner)
		v.Revision = s.revision
	}
	return v, err
}

// HidePairing only relinquishes an inline window opened by this session.
// A delayed collapse cannot dismiss Settings or another shell's request.
func (s *Authority) HidePairing(owner coreprotocol.Owner) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if owner.ClientID != "" && s.windowOwner == owner {
		s.closeWindowLocked()
		s.bumpLocked()
	}
}

func (s *Authority) openPairingLocked(ctx context.Context, owner coreprotocol.Owner) (coreprotocol.RemotePairing, error) {
	if err := ctx.Err(); err != nil {
		return coreprotocol.RemotePairing{}, err
	}
	if !s.config.Enabled {
		return coreprotocol.RemotePairing{}, ErrDisabled
	}
	if s.url == "" {
		return coreprotocol.RemotePairing{}, errors.New("core: the remote access service is not listening")
	}
	if !s.windowEnd.IsZero() && !s.windowOpenLocked() {
		s.closeWindowLocked()
	}
	s.windowOwner = owner
	s.windowEnd = s.now().Add(pairingLifetime)
	if s.timer != nil {
		s.timer.Stop()
	}
	end := s.windowEnd
	s.timer = time.AfterFunc(pairingLifetime, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.windowEnd.Equal(end) {
			s.closeWindowLocked()
			s.bumpLocked()
		}
	})
	s.bumpLocked()
	pairing := coreprotocol.RemotePairing{Open: true, ExpiresAt: s.windowEnd}
	for _, r := range s.requests {
		pairing.Requests = append(pairing.Requests, r.view)
	}
	return pairing, nil
}

// ClosePairing closes the window and refuses every waiting request.
func (s *Authority) ClosePairing() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeWindowLocked()
	s.bumpLocked()
}

func (s *Authority) closeWindowLocked() {
	s.windowOwner = coreprotocol.Owner{}
	s.windowEnd = time.Time{}
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	for _, r := range s.requests {
		r.answer <- ErrPairingClosed
	}
	s.requests = nil
}

// Decide gives the owner's answer to one waiting request.
func (s *Authority) Decide(ctx context.Context, id string, accept bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	i := slices.IndexFunc(s.requests, func(r *request) bool { return r.view.ID == id })
	if i < 0 {
		return ErrNoRequest
	}
	var answer error
	if !accept {
		answer = errRefused
	}
	s.requests[i].answer <- answer
	s.requests = slices.Delete(s.requests, i, i+1)
	s.bumpLocked()
	return nil
}

// PairingOpen implements remotelink.Host.
func (s *Authority) PairingOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config.Enabled && s.windowOpenLocked()
}

// Pair implements remotelink.Host: it shows the request to the owner and
// waits for their answer, the window's end or ctx.
func (s *Authority) Pair(ctx context.Context, req remotelink.PairRequest) (bool, error) {
	s.mu.Lock()
	if !s.config.Enabled || !s.windowOpenLocked() {
		s.mu.Unlock()
		return false, ErrPairingClosed
	}
	now := s.now()
	s.attempts = slices.DeleteFunc(s.attempts, func(at time.Time) bool { return now.Sub(at) >= time.Minute })
	if !remotelink.ValidDeviceName(req.Name) || !validName(req.Name) {
		s.mu.Unlock()
		return false, ErrDeviceName
	}
	if len(s.attempts) >= attemptsPerMinute || len(s.requests) >= maxRequests {
		s.mu.Unlock()
		return false, ErrPairingLimit
	}
	s.attempts = append(s.attempts, now)
	var id [9]byte
	_, _ = rand.Read(id[:])
	sas := req.SAS
	r := &request{answer: make(chan error, 1), view: coreprotocol.RemotePairingRequest{
		ID: base64.RawURLEncoding.EncodeToString(id[:]), Name: req.Name, Fingerprint: req.Identity.Fingerprint(), ExpiresAt: s.windowEnd,
	}}
	for _, e := range sas {
		r.view.Emoji = append(r.view.Emoji, e.Symbol)
		r.view.EmojiNames = append(r.view.EmojiNames, e.Name)
	}
	s.requests = append(s.requests, r)
	s.bumpLocked()
	s.mu.Unlock()
	select {
	case err := <-r.answer:
		if err == errRefused {
			return false, nil
		}
		return err == nil, err
	case <-ctx.Done():
		s.mu.Lock()
		if i := slices.Index(s.requests, r); i >= 0 {
			s.requests = slices.Delete(s.requests, i, i+1)
			s.bumpLocked()
		}
		s.mu.Unlock()
		return false, ctx.Err()
	}
}

// Register implements remotelink.Host. It stores an approved device and
// closes the window: one window admits one device.
func (s *Authority) Register(ctx context.Context, identity remotelink.PublicIdentity, name string) (string, error) {
	s.mu.Lock()
	now := s.now()
	id := identity.DeviceID()
	event := AuditEvent{At: now, Kind: "device_paired", DeviceID: id}
	err := s.file.Update(ctx, func(raw []byte) ([]byte, error) {
		r, err := decodeRegistry(raw)
		if err != nil {
			return nil, err
		}
		r.Devices = slices.DeleteFunc(r.Devices, func(d storedDevice) bool { return d.View.ID == id })
		if len(r.Devices) >= maxDevices {
			return nil, errors.New("core: device limit reached; revoke a device first")
		}
		r.Devices = append(r.Devices, storedDevice{
			View:     coreprotocol.RemoteDevice{ID: id, Name: name, Fingerprint: identity.Fingerprint(), CreatedAt: now},
			Identity: base64.StdEncoding.EncodeToString(identity.Bytes()),
		})
		appendAudit(&r, event)
		return json.Marshal(r)
	})
	if err == nil || fileio.WriteCommitted(err) {
		s.closeWindowLocked()
		s.bumpLocked()
	}
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	s.emit(event)
	return id, nil
}

// Device implements remotelink.Host: it admits a registered, unrevoked device
// while remote access is enabled, and records when it was last seen.
func (s *Authority) Device(ctx context.Context, identity remotelink.PublicIdentity) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.config.Enabled {
		return "", ErrDisabled
	}
	id := identity.DeviceID()
	err := s.file.Update(ctx, func(raw []byte) ([]byte, error) {
		r, err := decodeRegistry(raw)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(r.Devices, func(d storedDevice) bool { return d.View.ID == id })
		if i < 0 || !r.Devices[i].View.RevokedAt.IsZero() {
			return nil, ErrCredential
		}
		stored, err := storedIdentity(r.Devices[i])
		if err != nil || !bytes.Equal(stored.Bytes(), identity.Bytes()) {
			return nil, ErrCredential
		}
		r.Devices[i].View.LastSeen = s.now()
		return json.Marshal(r)
	})
	if err != nil {
		return "", err
	}
	s.bumpLocked()
	return id, nil
}

// CheckDevice revalidates a retained device without admitting a new link.
func (s *Authority) CheckDevice(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.config.Enabled {
		return ErrDisabled
	}
	return s.file.Update(ctx, func(raw []byte) ([]byte, error) {
		r, err := decodeRegistry(raw)
		if err != nil {
			return nil, err
		}
		for _, d := range r.Devices {
			if d.View.ID == id && d.View.RevokedAt.IsZero() {
				return nil, nil
			}
		}
		return nil, ErrCredential
	})
}

// Revoke durably revokes one device; the caller retires its live sessions.
func (s *Authority) Revoke(ctx context.Context, id string) error {
	s.mu.Lock()
	event := AuditEvent{At: s.now(), Kind: "device_revoked", DeviceID: id}
	changed := false
	err := s.file.Update(ctx, func(raw []byte) ([]byte, error) {
		r, err := decodeRegistry(raw)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(r.Devices, func(d storedDevice) bool { return d.View.ID == id })
		if i < 0 {
			return nil, ErrCredential
		}
		if !r.Devices[i].View.RevokedAt.IsZero() {
			return nil, nil
		}
		r.Devices[i].View.RevokedAt = event.At
		appendAudit(&r, event)
		changed = true
		return json.Marshal(r)
	})
	if err == nil && changed {
		s.bumpLocked()
	}
	s.mu.Unlock()
	if err == nil && changed {
		s.emit(event)
	}
	return err
}

// Config returns the committed policy.
func (s *Authority) Config() coreprotocol.RemoteAccessConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config
}

var _ remotelink.Host = (*Authority)(nil)

// Principal identifies the paired device of an authenticated link.
type Principal struct {
	DeviceID string
}

// ListenerState returns the committed policy and the live listener facts.
func (s *Authority) ListenerState() (config coreprotocol.RemoteAccessConfig, address, listenErr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config, s.url, s.listenErr
}
