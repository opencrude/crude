package app

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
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

// remoteBackendManager owns this computer's saved connections: paired HTTPS
// addresses of other computers' cores. Local admission is independent of the
// selected core.
type remoteBackendManager struct {
	home, profile string
	store         *remoteconn.Store
	logger        workspace.Logger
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

// errNeedsPairing is the answer for a connection without a usable device
// identity, such as one that an older Crude saved for SSH.
var errNeedsPairing = usertext.InputError("Pair the two computers again. On the other one, open Remote and choose Use my phone.")

func (m *remoteBackendManager) dial(c remoteconn.Connection, identity *remotelink.Identity) (remote.Dialer, error) {
	if err := c.Validate(); err != nil {
		return nil, err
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
	return shellport.RemoteStatus{State: "connected", Carrier: string(carrier), RTT: rtt, Name: client.ComputerName()}, err
}

// identity reads the device identity of a connection. A secret that is not
// a device seed was saved by a Crude before the web link.
func (m *remoteBackendManager) identity(ctx context.Context, c remoteconn.Connection) (*remotelink.Identity, string, error) {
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

// connect resolves a saved connection to its dialer.
func (m *remoteBackendManager) connect(ctx context.Context, id string) (remote.Dialer, string, error) {
	c, err := m.connection(ctx, id)
	if err != nil {
		return nil, "", err
	}
	identity, notice, err := m.identity(ctx, c)
	if err != nil {
		return nil, notice, err
	}
	dial, err := m.dial(c, identity)
	return dial, notice, err
}

func (m *remoteBackendManager) Test(ctx context.Context, id string) (shellport.RemoteStatus, error) {
	dial, notice, err := m.connect(ctx, id)
	if err != nil {
		return shellport.RemoteStatus{Notice: notice}, err
	}
	status, err := remoteProbe(ctx, dial)
	status.Notice = notice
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

// Pair starts a pairing with the core at the draft's address. A new device
// identity is made for every pairing. It is saved first, so a keychain
// problem stops the pairing before the host sees a request; it stays only
// when both people confirm the emoji and the paired connection works.
func (m *remoteBackendManager) Pair(ctx context.Context, draft shellport.RemoteConnectionDraft) (shellport.RemotePairing, error) {
	c := draft.Connection
	c.Fingerprint = ""
	if c.URL == "" {
		return nil, usertext.InputError("Paste the pairing link of the other computer.")
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if saved, err := m.connection(ctx, c.ID); err == nil && !saved.NeedsPairing() {
		return nil, usertext.InputError("This connection is already paired.")
	} else if err != nil && !errors.Is(err, remoteconn.ErrNotFound) {
		return nil, err
	}
	identity, err := remotelink.NewIdentity()
	if err != nil {
		return nil, err
	}
	notice := ""
	secrets, err := m.secrets(draft.AllowFileFallback, func(text string) { notice = text })
	if err == nil {
		err = secrets.Set(ctx, c.ID, base64.RawURLEncoding.EncodeToString(identity.Seed()))
	}
	if errors.Is(err, remoteconn.ErrSecretUnavailable) && !draft.AllowFileFallback {
		return nil, shellport.ErrRemoteIdentityStorage
	}
	if err != nil {
		return nil, usertext.InputError("Crude could not save the identity of this device. Nothing was sent to the other computer.")
	}
	pairCtx, cancel := context.WithTimeout(context.Background(), remotePairingTime)
	p := &remotePairing{manager: m, connection: c, nameByAddress: draft.NameByAddress, identity: identity, notice: notice, secrets: secrets, cancel: cancel,
		sas: make(chan remotelink.Comparison, 1), answer: make(chan bool, 1), done: make(chan remotePairResult, 1)}
	go p.run(pairCtx, draft.Pin)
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

// The states of a pairing: open until Finish takes it, or until it is
// cancelled or expires and its goroutine removes the identity it saved.
const (
	pairingOpen = iota
	pairingFinishing
	pairingAbandoned
)

type remotePairing struct {
	manager    *remoteBackendManager
	connection remoteconn.Connection
	// nameByAddress lets the computer name its connection.
	nameByAddress bool
	identity      *remotelink.Identity
	secrets       *remoteconn.Secrets
	notice        string
	comparison    remotelink.Comparison
	cancel        context.CancelFunc
	sas           chan remotelink.Comparison
	answer        chan bool
	done          chan remotePairResult
	mu            sync.Mutex
	state         int
}

func (p *remotePairing) String() string   { return "[remote pairing redacted]" }
func (p *remotePairing) GoString() string { return p.String() }

// take moves an open pairing to state; only one owner ever succeeds.
func (p *remotePairing) take(state int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state != pairingOpen {
		return false
	}
	p.state = state
	return true
}

// run owns the link of one pairing. When the pairing ends without Finish,
// it removes the device identity that Pair saved.
func (p *remotePairing) run(ctx context.Context, pin string) {
	link, result, err := p.manager.dialLink(ctx, p.connection.URL, remotelink.ClientConfig{Identity: p.identity, CoreFingerprint: pin, Pair: true, DeviceName: remoteDeviceName(p.manager.profile),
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
		// Finish dials again with the saved identity, which proves the
		// identity the host registered.
		_ = link.Close()
	}
	p.done <- remotePairResult{result: result, err: err}
	<-ctx.Done()
	if p.take(pairingAbandoned) {
		p.forget()
	}
}

// forget removes the identity of a pairing that did not save a connection.
func (p *remotePairing) forget() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := p.secrets.Delete(ctx, p.connection.ID); err != nil && p.manager.logger != nil {
		p.manager.logger.Warn("REMOTE", "pairing_identity_cleanup_failed", "error", err.Error())
	}
}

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

func (p *remotePairing) Finish(ctx context.Context, match bool) (status shellport.RemoteStatus, err error) {
	if !p.take(pairingFinishing) {
		return shellport.RemoteStatus{}, errors.New("this pairing has already ended")
	}
	saved := false
	defer func() {
		p.cancel()
		if !saved {
			p.forget()
		}
	}()
	p.answer <- match
	var r remotePairResult
	select {
	case r = <-p.done:
	case <-ctx.Done():
		return shellport.RemoteStatus{}, ctx.Err()
	}
	if !match {
		return shellport.RemoteStatus{}, usertext.InputError("Pairing stopped because the pictures were not the same. Nothing was saved.")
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
	status, err = remoteProbe(ctx, dial)
	status.Notice = p.notice
	if err != nil {
		return status, usertext.InputError("The other computer accepted this one, but the test connection failed. Remove this device there, then pair again.")
	}
	if p.nameByAddress {
		if snapshot, err := p.manager.store.Snapshot(ctx); err == nil {
			named := c
			named.Name = remoteconn.UniqueName(snapshot.Connections, status.Name)
			if named.Validate() == nil {
				c = named
			}
		}
	}
	if err = p.manager.store.Save(ctx, c); err != nil {
		return status, fmt.Errorf("the connection was not saved: %w", err)
	}
	status.Name = c.Name
	saved = true
	return status, nil
}

// remotePairingError turns a refused or failed pairing into the next step.
func remotePairingError(err error) error {
	var refused *remotelink.RefusedError
	var unverified *tls.CertificateVerificationError
	switch {
	case errors.As(err, &unverified):
		return usertext.InputError("Crude could not verify the other computer. Copy its full pairing link and paste it here.")
	case errors.As(err, &refused) && refused.Code == remotelink.CodePairingClosed:
		return usertext.InputError("The other computer is not pairing now. There, open Remote and choose Use my phone. Then try again.")
	case errors.As(err, &refused) && refused.Code == remotelink.CodePairingRefused:
		return usertext.InputError("The owner of the other computer refused. Nothing was saved.")
	case errors.As(err, &refused):
		return usertext.InputError("The other computer refused the pairing: " + refused.Message)
	case errors.Is(err, remotelink.ErrCoreIdentity):
		return usertext.InputError("The identity of the other computer does not match the pairing link. Someone can be between the two computers. Do not continue.")
	case errors.Is(err, remotelink.ErrPairingMismatch):
		return usertext.InputError("Pairing stopped because the pictures were not the same. Nothing was saved.")
	case errors.Is(err, context.DeadlineExceeded):
		return usertext.InputError("The pairing took too long. On the other computer, choose Use my phone again, and use the new link.")
	case err != nil:
		return fmt.Errorf("could not reach the other computer: %w", err)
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
		var err error
		dial, notice, err = m.connect(ctx, id)
		if err != nil {
			return nil, err
		}
		namespace = "remote:" + id
	}
	attached, err := remote.Attach(ctx, remote.Options{Root: root, Entry: coreprotocol.EntryIntent{Explicit: true}, Dial: dial, Namespace: namespace, ClientID: shellClientID(m.profile, namespace), Logger: m.logger})
	if err == nil && notice != "" {
		attached.AddStartupIssues([]statuscenter.OperationIssue{{Title: "Remote credential storage", Summary: notice, Guidance: "Pair again with an OS keychain to move future device credentials out of private-file storage."}})
	}
	return attached, err
}

// Folders opens folder navigation on a saved connection's computer. It
// attaches no workspace; the caller closes it.
func (m *remoteBackendManager) Folders(ctx context.Context, id string) (shellport.RemoteFolders, error) {
	if id == remoteconn.Local {
		return nil, errors.New("browse local folders with the workspace picker")
	}
	dial, _, err := m.connect(ctx, id)
	if err != nil {
		return nil, err
	}
	namespace := "remote:" + id
	folders, err := remote.ConnectStartup(ctx, remote.Options{Root: "/", Dial: dial, Namespace: namespace, ClientID: shellClientID(m.profile, namespace+"\x00folders"), Logger: m.logger})
	if err != nil {
		return nil, err
	}
	return folders, nil
}

func (m *remoteBackendManager) RecordUse(ctx context.Context, id, root string) error {
	return m.store.RecordUse(ctx, id, remoteconn.RecentWorkspace{Path: root, Name: filepath.Base(root), OpenedAt: time.Now()})
}
