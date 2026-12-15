package app

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/remoteconn"
	"crude/core/remotelink"
	"crude/core/shellport"
	"crude/core/shellport/remote"
	"crude/types/statuscenter"
	"crude/types/usertext"
	"crude/workspace"
)

// The shell host supplies its authenticated SSH dialer. Local and web
// admissions remain independent of the selected core.
type remoteBackendManager struct {
	home, profile string
	store         *remoteconn.Store
	logger        workspace.Logger
	ssh           func(remoteconn.Connection) remote.Dialer
	keyring       remoteconn.Keyring
	// dialLink opens a link for a pairing; tests replace it.
	dialLink func(context.Context, string, remotelink.ClientConfig) (*remotelink.Link, remotelink.ClientResult, error)
}

// remotePairingTime bounds one pairing: the host's pairing window lasts five
// minutes, and both people compare the emoji inside it.
const remotePairingTime = 5 * time.Minute

func newRemoteBackendManager(home, profile string, logger workspace.Logger) (*remoteBackendManager, error) {
	store, err := remoteconn.Open(filepath.Join(DataDir(home), "remotes", "connections.json"))
	if err != nil {
		return nil, err
	}
	return &remoteBackendManager{home: home, profile: profile, store: store, logger: logger, dialLink: coreclient.DialLink}, nil
}

func (m *remoteBackendManager) Snapshot(ctx context.Context) (remoteconn.Snapshot, error) {
	return m.store.Snapshot(ctx)
}

func (m *remoteBackendManager) secrets(allow bool, notice func(string)) (*remoteconn.Secrets, error) {
	return remoteconn.OpenSecrets(filepath.Join(DataDir(m.home), "remotes"), remoteconn.SecretOptions{Keyring: m.keyring, AllowFileFallback: allow, Notice: notice})
}

func (m *remoteBackendManager) connection(ctx context.Context, id string) (remoteconn.Connection, error) {
	s, err := m.Snapshot(ctx)
	if err != nil {
		return remoteconn.Connection{}, err
	}
	for _, c := range s.Connections {
		if c.ID == id {
			return c, nil
		}
	}
	return remoteconn.Connection{}, remoteconn.ErrNotFound
}

// errNeedsPairing is the answer for a web connection without a usable device
// identity, such as one saved by a Crude before the web link.
var errNeedsPairing = usertext.InputError("Pair this device with the host again. On the host, open Settings, Remote access and choose Pair a device.")

func (m *remoteBackendManager) dial(c remoteconn.Connection, identity *remotelink.Identity) (remote.Dialer, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if c.Kind == remoteconn.KindSSH {
		if m.ssh != nil {
			return m.ssh(c), nil
		}
		// The fixed-command SSH transport is safe, but install is a host
		// responsibility. No unverified network fallback is introduced.
		return shellDialer(m.home, CLIFlags{SSHHost: c.Host, SSHUser: c.User, SSHPort: c.Port, SSHIdentity: c.IdentityFile}), nil
	}
	if c.NeedsPairing() || c.URL == "" || identity == nil {
		return nil, errNeedsPairing
	}
	carrier := coreclient.LinkCarrier(c.URL, identity, c.Fingerprint)
	return func(ctx context.Context, id string) (*coreclient.Client, error) {
		return coreclient.Dial(ctx, carrier, id)
	}, nil
}

func remoteProbe(ctx context.Context, dial remote.Dialer) (shellport.RemoteStatus, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return shellport.RemoteStatus{}, err
	}
	client, err := dial(ctx, fmt.Sprintf("remote-test-%x", nonce))
	if err != nil {
		return shellport.RemoteStatus{}, err
	}
	carrier, rtt := client.Carrier()
	err = client.Close()
	return shellport.RemoteStatus{State: "connected", Carrier: string(carrier), RTT: rtt}, err
}

// identity reads the device identity of a web connection. A secret that is
// not a device seed was saved by a Crude before the web link.
func (m *remoteBackendManager) identity(ctx context.Context, c remoteconn.Connection) (*remotelink.Identity, string, error) {
	if c.Kind != remoteconn.KindWeb {
		return nil, "", nil
	}
	if c.NeedsPairing() {
		return nil, "", errNeedsPairing
	}
	notice := ""
	s, err := m.secrets(true, func(text string) { notice = text })
	if err != nil {
		return nil, "", err
	}
	value, err := s.Get(ctx, c.ID)
	if errors.Is(err, remoteconn.ErrNotFound) {
		return nil, notice, errNeedsPairing
	}
	if err != nil {
		return nil, notice, err
	}
	seed, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, notice, errNeedsPairing
	}
	identity, err := remotelink.IdentityFromSeed(seed)
	clear(seed)
	if err != nil {
		return nil, notice, errNeedsPairing
	}
	return identity, notice, nil
}

func (m *remoteBackendManager) Test(ctx context.Context, c remoteconn.Connection) (shellport.RemoteStatus, error) {
	if c.Kind == remoteconn.KindWeb {
		old, err := m.connection(ctx, c.ID)
		if err != nil || !sameRemoteAuthority(old, c) {
			return shellport.RemoteStatus{}, usertext.InputError("Pair this device with the host before testing. A device identity is never used for a changed address or core.")
		}
	}
	identity, notice, err := m.identity(ctx, c)
	if err != nil {
		return shellport.RemoteStatus{Notice: notice}, err
	}
	dial, err := m.dial(c, identity)
	if err != nil {
		return shellport.RemoteStatus{}, err
	}
	status, err := remoteProbe(ctx, dial)
	status.Notice = notice
	return status, err
}

func sameRemoteAuthority(a, b remoteconn.Connection) bool {
	return a.Kind == b.Kind && a.URL == b.URL && a.Fingerprint == b.Fingerprint
}

// Save tests and stores a connection that needs no new pairing: an SSH
// connection, or a paired web connection with the same address and core.
func (m *remoteBackendManager) Save(ctx context.Context, draft shellport.RemoteConnectionDraft) (shellport.RemoteStatus, error) {
	c := draft.Connection
	if err := c.Validate(); err != nil {
		return shellport.RemoteStatus{}, err
	}
	if c.Kind == remoteconn.KindWeb {
		old, err := m.connection(ctx, c.ID)
		if err != nil || !sameRemoteAuthority(old, c) || c.NeedsPairing() || (draft.Pin != "" && draft.Pin != c.Fingerprint) {
			return shellport.RemoteStatus{}, errNeedsPairing
		}
	}
	status, err := m.Test(ctx, c)
	if err == nil {
		err = m.store.Save(ctx, c)
	}
	return status, err
}

// remoteDeviceName names this computer on the host's device list.
func remoteDeviceName(profile string) string {
	name := "Crude"
	if host, err := os.Hostname(); err == nil && host != "" {
		name = "Crude on " + host
	} else if profile != "" {
		name = "Crude " + profile
	}
	for !remotelink.ValidDeviceName(name) && name != "" {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if !remotelink.ValidDeviceName(name) {
		return "Crude"
	}
	return name
}

// Pair starts a pairing with the core at the draft's web address. A new
// device identity is made for every pairing; it is saved only after both
// people confirm the emoji and the paired connection works.
func (m *remoteBackendManager) Pair(ctx context.Context, draft shellport.RemoteConnectionDraft) (shellport.RemotePairing, error) {
	c := draft.Connection
	c.Fingerprint = ""
	if c.Kind != remoteconn.KindWeb || c.URL == "" {
		return nil, usertext.InputError("Enter the web address that Crude shows on the host.")
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	identity, err := remotelink.NewIdentity()
	if err != nil {
		return nil, err
	}
	pairCtx, cancel := context.WithTimeout(context.Background(), remotePairingTime)
	p := &remotePairing{manager: m, connection: c, allowFile: draft.AllowFileFallback, identity: identity, cancel: cancel,
		sas: make(chan remotelink.Comparison, 1), answer: make(chan bool, 1), done: make(chan remotePairResult, 1)}
	go func() {
		link, result, err := m.dialLink(pairCtx, c.URL, remotelink.ClientConfig{Identity: identity, CoreFingerprint: draft.Pin, Pair: true, DeviceName: remoteDeviceName(m.profile),
			Confirm: func(ctx context.Context, sas remotelink.Comparison) (bool, error) {
				p.sas <- sas
				select {
				case match := <-p.answer:
					return match, nil
				case <-ctx.Done():
					return false, ctx.Err()
				}
			}})
		if link != nil {
			// The test below dials again with the saved identity, which
			// proves the identity the host registered.
			_ = link.Close()
		}
		p.done <- remotePairResult{result: result, err: err}
	}()
	select {
	case sas := <-p.sas:
		p.comparison = sas
		return p, nil
	case r := <-p.done:
		cancel()
		return nil, remotePairingError(r.err)
	case <-ctx.Done():
		cancel()
		return nil, ctx.Err()
	}
}

type remotePairResult struct {
	result remotelink.ClientResult
	err    error
}

type remotePairing struct {
	manager    *remoteBackendManager
	connection remoteconn.Connection
	allowFile  bool
	identity   *remotelink.Identity
	comparison remotelink.Comparison
	cancel     context.CancelFunc
	sas        chan remotelink.Comparison
	answer     chan bool
	done       chan remotePairResult
	once       sync.Once
}

func (p *remotePairing) String() string   { return "[remote pairing redacted]" }
func (p *remotePairing) GoString() string { return p.String() }

func (p *remotePairing) HostFingerprint() string { return p.comparison.HostFingerprint }

func (p *remotePairing) Emoji() []string {
	out := make([]string, len(p.comparison.SAS))
	for i, e := range p.comparison.SAS {
		out[i] = e.Symbol
	}
	return out
}

func (p *remotePairing) EmojiNames() []string {
	out := make([]string, len(p.comparison.SAS))
	for i, e := range p.comparison.SAS {
		out[i] = e.Name
	}
	return out
}

func (p *remotePairing) Cancel() { p.cancel() }

func (p *remotePairing) Finish(ctx context.Context, match bool) (shellport.RemoteStatus, error) {
	answered := false
	p.once.Do(func() { p.answer <- match; answered = true })
	if !answered {
		return shellport.RemoteStatus{}, errors.New("this pairing has already ended")
	}
	var r remotePairResult
	select {
	case r = <-p.done:
	case <-ctx.Done():
		p.cancel()
		return shellport.RemoteStatus{}, ctx.Err()
	}
	defer p.cancel()
	if !match {
		return shellport.RemoteStatus{}, usertext.InputError("Pairing stopped because the emoji did not match. Nothing was saved.")
	}
	if r.err != nil {
		return shellport.RemoteStatus{}, remotePairingError(r.err)
	}
	c := p.connection
	c.Fingerprint = r.result.Core.Fingerprint()
	dial, err := p.manager.dial(c, p.identity)
	if err != nil {
		return shellport.RemoteStatus{}, err
	}
	status, err := remoteProbe(ctx, dial)
	if err != nil {
		return status, usertext.InputError("The host admitted this device, but the test connection failed. Remove the device on the host and pair again.")
	}
	secrets, err := p.manager.secrets(p.allowFile, func(text string) { status.Notice = text })
	if err == nil {
		err = secrets.Set(ctx, c.ID, base64.RawURLEncoding.EncodeToString(p.identity.Seed()))
	}
	if err != nil {
		return status, usertext.InputError("The device identity could not be saved. Allow private-file storage if the system keychain is unavailable, then pair again.")
	}
	if err = p.manager.store.Save(ctx, c); err != nil {
		return status, fmt.Errorf("the device identity was saved, but the connection was not: %w", err)
	}
	return status, nil
}

// remotePairingError turns a refused or failed pairing into the next step.
func remotePairingError(err error) error {
	var refused *remotelink.RefusedError
	var unverified *tls.CertificateVerificationError
	switch {
	case errors.As(err, &unverified):
		return usertext.InputError("Crude could not verify the certificate. Check the host and paste its full pairing link.")
	case errors.As(err, &refused) && refused.Code == remotelink.CodePairingClosed:
		return usertext.InputError("The host is not pairing now. On the host, open Settings, Remote access and choose Pair a device, then try again.")
	case errors.As(err, &refused) && refused.Code == remotelink.CodePairingRefused:
		return usertext.InputError("The host owner refused this device. Nothing was saved.")
	case errors.As(err, &refused):
		return usertext.InputError("The host refused the pairing: " + refused.Message)
	case errors.Is(err, remotelink.ErrCoreIdentity):
		return usertext.InputError("The host's identity does not match the pairing address. Someone may be intercepting the connection; do not continue.")
	case errors.Is(err, remotelink.ErrPairingMismatch):
		return usertext.InputError("Pairing stopped because the emoji did not match. Nothing was saved.")
	case errors.Is(err, context.DeadlineExceeded):
		return usertext.InputError("The pairing took too long. Open the pairing window on the host and try again.")
	case err != nil:
		return fmt.Errorf("could not reach the host: %w", err)
	}
	return nil
}

func (m *remoteBackendManager) Remove(ctx context.Context, id string) error {
	if id == remoteconn.Local {
		return errors.New("local cannot be removed")
	}
	secrets, err := m.secrets(true, func(string) {})
	if err == nil {
		err = secrets.Delete(ctx, id)
	}
	if err != nil {
		return err
	}
	return m.store.Remove(ctx, id)
}

func (m *remoteBackendManager) Attach(ctx context.Context, id, root string) (shellport.Workspace, error) {
	if strings.TrimSpace(root) == "" {
		return nil, errors.New("enter a workspace path on the destination backend")
	}
	dial := remote.Dialer(func(ctx context.Context, clientID string) (*coreclient.Client, error) {
		return ConnectCore(ctx, m.home, clientID)
	})
	namespace := ""
	notice := ""
	if id != remoteconn.Local {
		c, err := m.connection(ctx, id)
		if err != nil {
			return nil, err
		}
		identity, warning, err := m.identity(ctx, c)
		notice = warning
		if err != nil {
			return nil, err
		}
		dial, err = m.dial(c, identity)
		if err != nil {
			return nil, err
		}
		namespace = "remote:" + id
	}
	attached, err := remote.Attach(ctx, remote.Options{Root: root, Entry: coreprotocol.EntryIntent{Explicit: true}, Dial: dial, Namespace: namespace, ClientID: shellClientID(m.profile, namespace), Logger: m.logger})
	if err == nil && notice != "" {
		attached.AddStartupIssues([]statuscenter.OperationIssue{{Title: "Remote credential storage", Summary: notice, Guidance: "Re-pair with an OS keychain to move future device credentials out of private-file storage."}})
	}
	return attached, err
}

func (m *remoteBackendManager) RecordUse(ctx context.Context, id, root string) error {
	return m.store.RecordUse(ctx, id, remoteconn.RecentWorkspace{Path: root, Name: filepath.Base(root), OpenedAt: time.Now()})
}

func (m *remoteBackendManager) SSHConfigHosts(ctx context.Context) ([]string, error) {
	// This is the user's SSH configuration, not a Crude data path.
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(home, ".ssh", "config"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return readSSHConfigHosts(ctx, io.LimitReader(f, 1<<20))
}
func readSSHConfigHosts(ctx context.Context, r io.Reader) ([]string, error) {
	scan := bufio.NewScanner(r)
	seen := map[string]bool{}
	var hosts []string
	for scan.Scan() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line := strings.TrimSpace(scan.Text())
		parts := strings.Fields(line)
		if len(parts) > 0 && strings.HasPrefix(strings.ToLower(parts[0]), "host=") {
			parts = append([]string{"Host", parts[0][5:]}, parts[1:]...)
		}
		if len(parts) < 2 || !strings.EqualFold(parts[0], "Host") {
			continue
		}
		for _, host := range parts[1:] {
			if strings.HasPrefix(host, "#") {
				break
			}
			if strings.ContainsAny(host, "*!?[]\"'\\/") || seen[host] {
				continue
			}
			if (remoteconn.Connection{ID: "alias", Name: "alias", Kind: "ssh", Host: host}).Validate() != nil {
				continue
			}
			seen[host] = true
			hosts = append(hosts, host)
			if len(hosts) == 256 {
				return hosts, nil
			}
		}
	}
	return hosts, scan.Err()
}
