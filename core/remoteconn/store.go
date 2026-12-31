package remoteconn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"crude/core/remotelink"
	"crude/internal/buildinfo"
	"crude/types/usertext"
	"crude/workspace/fileio"
)

const Local = "local"

var ErrNotFound = errors.New("remoteconn: connection not found")

// Connection is one saved remote computer: the HTTPS address of its core and
// the core identity that pairing pinned. The device identity is a secret kept
// by Secrets under the connection ID.
type Connection struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	URL         string `json:"url,omitempty"`         // the core's https address
	Fingerprint string `json:"fingerprint,omitempty"` // the paired core's identity
}

// NeedsPairing reports a connection that has no paired core yet. A connection
// that an older Crude saved for SSH or a direct carrier is in this state.
func (c Connection) NeedsPairing() bool { return c.Fingerprint == "" }

// Destination is where the connection goes, for display. Every connection
// uses HTTPS, so the scheme is left out; any other scheme stays visible.
func (c Connection) Destination() string {
	if rest, ok := strings.CutPrefix(c.URL, "https://"); ok {
		return strings.TrimSuffix(rest, "/")
	}
	return c.URL
}

const snapshotVersion = 3

type RecentWorkspace struct {
	Path     string    `json:"path"`
	Name     string    `json:"name"`
	OpenedAt time.Time `json:"opened_at"`
}

type Snapshot struct {
	Version     int                          `json:"version"`
	Connections []Connection                 `json:"connections"`
	Recent      map[string][]RecentWorkspace `json:"recent"`
	LastBackend string                       `json:"last_backend"`
}

type Store struct{ file *PrivateFile }

// DefaultPath is beside the clientstate database, never on the selected core.
func DefaultPath() (string, error) {
	home, err := buildinfo.Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, buildinfo.DataDir(), "remotes", "connections.json"), nil
}

func Open(path string) (*Store, error) {
	f, err := OpenPrivateFile(path)
	if err != nil {
		return nil, err
	}
	s := &Store{file: f}
	if err := s.updateFormat(filepath.Dir(path)); err != nil {
		return nil, err
	}
	_, err = s.Snapshot(context.Background())
	return s, err
}

// updateFormat moves an older document to the current format once. The
// document as it was on disk stays beside the new one as
// connections.v<version>.json. Each step is frozen: it reads only the format
// that it was written for.
func (s *Store) updateFormat(dir string) error {
	return s.file.Update(context.Background(), func(raw []byte) ([]byte, error) {
		var head struct {
			Version int `json:"version"`
		}
		if raw == nil || json.Unmarshal(raw, &head) != nil || head.Version < 1 || head.Version >= snapshotVersion {
			return nil, nil
		}
		next, err := upgradeDocument(raw, head.Version)
		if err != nil {
			return nil, err
		}
		backup := filepath.Join(dir, fmt.Sprintf("connections.v%d.json", head.Version))
		if err := fileio.WriteAtomicChecked(backup, raw, 0600, nil); err != nil {
			return nil, err
		}
		return next, nil
	})
}

// upgradeDocument applies the steps from version to the current format and
// checks the result with the current reader.
func upgradeDocument(raw []byte, version int) ([]byte, error) {
	var err error
	if version == 1 {
		if raw, err = updateV1(raw); err != nil {
			return nil, err
		}
		version = 2
	}
	if version == 2 {
		if raw, err = updateV2(raw); err != nil {
			return nil, err
		}
	}
	if _, err := decodeSnapshot(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func cleanText(s string, max int, required bool) bool {
	if len(s) > max || !utf8.ValidString(s) || (required && strings.TrimSpace(s) == "") {
		return false
	}
	return !strings.ContainsFunc(s, unicode.IsControl)
}

// DisplayFingerprint groups an identity in fours for comparison on both screens.
func DisplayFingerprint(value string) string {
	var groups []string
	for len(value) > 4 {
		groups = append(groups, value[:4])
		value = value[4:]
	}
	return strings.Join(append(groups, value), " ")
}

// DisplayHostIdentity puts the recognition aid below the complete host pin.
// Certificate digests and device keys use DisplayFingerprint alone.
func DisplayHostIdentity(pin string) string {
	identity := DisplayFingerprint(pin)
	if symbols := remotelink.HostEmoji(pin); symbols != "" {
		identity += "\n" + symbols
	}
	return identity
}

// ValidFingerprint accepts a core link fingerprint: 32 lowercase base32
// characters, as the core's remote access settings show it.
func ValidFingerprint(s string) bool {
	if len(s) != 32 {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '2' || r > '7') })
}

// ParseWebAddress splits an address copied from the core into the address
// and the fingerprint in its #pair= fragment. The fragment is optional.
func ParseWebAddress(raw string) (address, fingerprint string, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" {
		return "", "", usertext.InputError("Enter the web address that Crude shows on the host, for example https://laptop.example.ts.net.")
	}
	if u.Fragment != "" {
		fingerprint, ok := strings.CutPrefix(u.Fragment, "pair=")
		fingerprint = strings.ToLower(fingerprint)
		if !ok || !ValidFingerprint(fingerprint) {
			return "", "", usertext.InputError("The address has a damaged pairing part. Copy it again from the host.")
		}
		u.Fragment = fingerprint
	}
	fingerprint = u.Fragment
	u.Fragment, u.RawFragment = "", ""
	u.Path = strings.TrimSuffix(u.Path, "/")
	if len(u.String()) > 2048 {
		return "", "", usertext.InputError("The web address is too long.")
	}
	return u.String(), fingerprint, nil
}

// UniqueName keeps the names of connections apart: a second laptop is laptop 2.
// An empty name stays empty.
func UniqueName(connections []Connection, name string) string {
	if name = strings.TrimSpace(name); name == "" {
		return ""
	}
	taken := map[string]bool{Local: true}
	for _, c := range connections {
		taken[strings.ToLower(c.Name)] = true
	}
	candidate := name
	for n := 2; taken[strings.ToLower(candidate)]; n++ {
		candidate = fmt.Sprintf("%s %d", name, n)
	}
	return candidate
}

func (c Connection) Validate() error {
	switch {
	case !cleanText(c.ID, 128, true) || c.ID == Local || strings.ContainsAny(c.ID, "/\\"):
		return errors.New("remoteconn: invalid connection ID")
	case !cleanText(c.Name, 256, true):
		return usertext.InputError("Enter a name for the connection.")
	case c.Fingerprint != "" && !ValidFingerprint(c.Fingerprint):
		return usertext.InputError("The saved core identity is damaged. Pair this device again.")
	case c.URL == "":
		if c.Fingerprint != "" {
			return usertext.InputError("Enter the web address that Crude shows on the host.")
		}
		return nil
	}
	address, fingerprint, err := ParseWebAddress(c.URL)
	if err != nil {
		return err
	}
	if address != c.URL || fingerprint != "" {
		return usertext.InputError("Save the web address without its pairing part.")
	}
	return nil
}

// v1Connection is a connection saved by a Crude before the web link: direct
// connections used QUIC or TLS with a certificate pin and a bearer token.
type v1Connection struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Host         string `json:"host"`
	User         string `json:"user,omitempty"`
	Port         int    `json:"port,omitempty"`
	IdentityFile string `json:"identity_file,omitempty"`
	Fingerprint  string `json:"fingerprint,omitempty"`
	Carrier      string `json:"carrier,omitempty"`
}

// v2Connection is a connection saved by a Crude with SSH and web connections.
type v2Connection struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Host         string `json:"host,omitempty"`
	User         string `json:"user,omitempty"`
	Port         int    `json:"port,omitempty"`
	IdentityFile string `json:"identity_file,omitempty"`
	URL          string `json:"url,omitempty"`
	Fingerprint  string `json:"fingerprint,omitempty"`
}

type v2Snapshot struct {
	Version     int                          `json:"version"`
	Connections []v2Connection               `json:"connections"`
	Recent      map[string][]RecentWorkspace `json:"recent"`
	LastBackend string                       `json:"last_backend"`
}

// updateV1 moves a version 1 document to version 2. SSH connections keep
// their settings. A direct connection becomes a web connection that must
// have its address entered and pair again, because the old carriers and
// their credentials do not exist now. Names, recent workspaces and the last
// backend are kept.
func updateV1(raw []byte) ([]byte, error) {
	var old struct {
		Version     int                          `json:"version"`
		Connections []v1Connection               `json:"connections"`
		Recent      map[string][]RecentWorkspace `json:"recent"`
		LastBackend string                       `json:"last_backend"`
	}
	if err := DecodeDocument(raw, &old); err != nil || old.Version != 1 {
		return nil, errors.New("remoteconn: invalid saved connections")
	}
	next := v2Snapshot{Version: 2, Recent: old.Recent, LastBackend: old.LastBackend}
	for _, c := range old.Connections {
		converted := v2Connection{ID: c.ID, Name: c.Name, Kind: "ssh", Host: c.Host, User: c.User, Port: c.Port, IdentityFile: c.IdentityFile}
		if c.Kind == "direct" {
			converted = v2Connection{ID: c.ID, Name: c.Name, Kind: "web"}
		}
		next.Connections = append(next.Connections, converted)
	}
	return json.Marshal(next)
}

// updateV2 moves a version 2 document to version 3, where every connection
// is a paired HTTPS address. A web connection keeps its address and paired
// core. An SSH connection keeps its name and recent workspaces and needs an
// address and a new pairing: an SSH host key never proves trust in a URL.
func updateV2(raw []byte) ([]byte, error) {
	var old v2Snapshot
	if err := DecodeDocument(raw, &old); err != nil || old.Version != 2 {
		return nil, errors.New("remoteconn: invalid saved connections")
	}
	next := Snapshot{Version: 3, Recent: old.Recent, LastBackend: old.LastBackend}
	for _, c := range old.Connections {
		converted := Connection{ID: c.ID, Name: c.Name}
		if c.Kind == "web" {
			converted.URL, converted.Fingerprint = c.URL, c.Fingerprint
		}
		next.Connections = append(next.Connections, converted)
	}
	return json.Marshal(next)
}

func decodeSnapshot(raw []byte) (Snapshot, error) {
	if raw == nil {
		return Snapshot{Version: snapshotVersion, Recent: map[string][]RecentWorkspace{}, LastBackend: Local}, nil
	}
	var s Snapshot
	if err := DecodeDocument(raw, &s); err != nil {
		return Snapshot{}, err
	}
	if s.Version != snapshotVersion {
		return Snapshot{}, fmt.Errorf("remoteconn: unsupported document version %d", s.Version)
	}
	seen := map[string]bool{Local: true}
	for _, c := range s.Connections {
		if c.Validate() != nil || seen[c.ID] {
			return Snapshot{}, errors.New("remoteconn: invalid saved connections")
		}
		seen[c.ID] = true
	}
	if !seen[s.LastBackend] {
		return Snapshot{}, errors.New("remoteconn: unknown saved backend")
	}
	for id, recent := range s.Recent {
		if !seen[id] || len(recent) > 20 {
			return Snapshot{}, errors.New("remoteconn: invalid workspace recency")
		}
		for _, w := range recent {
			if !cleanText(w.Path, 4096, true) || !cleanText(w.Name, 256, false) {
				return Snapshot{}, errors.New("remoteconn: invalid workspace recency")
			}
		}
	}
	if s.Recent == nil {
		s.Recent = map[string][]RecentWorkspace{}
	}
	return s, nil
}

func (s *Store) Snapshot(ctx context.Context) (Snapshot, error) {
	var out Snapshot
	err := s.file.Update(ctx, func(raw []byte) ([]byte, error) { var err error; out, err = decodeSnapshot(raw); return nil, err })
	return out, err
}

func (s *Store) update(ctx context.Context, fn func(*Snapshot) error) error {
	return s.file.Update(ctx, func(raw []byte) ([]byte, error) {
		snap, err := decodeSnapshot(raw)
		if err != nil {
			return nil, err
		}
		if err = fn(&snap); err != nil {
			return nil, err
		}
		return json.Marshal(snap)
	})
}

// Save stores a connection. A connection is saved only once paired, so it
// always has an address and the core identity it is pinned to.
func (s *Store) Save(ctx context.Context, c Connection) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if c.URL == "" || c.Fingerprint == "" {
		return errors.New("remoteconn: pair a connection before saving it")
	}
	return s.update(ctx, func(s *Snapshot) error {
		for i := range s.Connections {
			if s.Connections[i].ID == c.ID {
				s.Connections[i] = c
				return nil
			}
		}
		if len(s.Connections) >= 256 {
			return errors.New("remoteconn: connection limit reached")
		}
		s.Connections = append(s.Connections, c)
		return nil
	})
}

// Remove removes metadata only. The host must delete the credential first;
// secret deletion failure must leave the visible connection available to retry.
func (s *Store) Remove(ctx context.Context, id string) error {
	return s.update(ctx, func(s *Snapshot) error {
		i := slices.IndexFunc(s.Connections, func(c Connection) bool { return c.ID == id })
		if i < 0 {
			return ErrNotFound
		}
		s.Connections = slices.Delete(s.Connections, i, i+1)
		delete(s.Recent, id)
		if s.LastBackend == id {
			s.LastBackend = Local
		}
		return nil
	})
}

// RecordUse is called only after successful destination attachment, never on a
// connect attempt. The path is opaque and belongs to that backend's filesystem.
func (s *Store) RecordUse(ctx context.Context, id string, w RecentWorkspace) error {
	if !cleanText(w.Path, 4096, true) || !cleanText(w.Name, 256, false) || w.OpenedAt.IsZero() {
		return errors.New("remoteconn: invalid recent workspace")
	}
	return s.update(ctx, func(s *Snapshot) error {
		if id != Local && !slices.ContainsFunc(s.Connections, func(c Connection) bool { return c.ID == id }) {
			return ErrNotFound
		}
		recent := slices.DeleteFunc(s.Recent[id], func(old RecentWorkspace) bool { return old.Path == w.Path })
		recent = append(recent, w)
		slices.SortStableFunc(recent, func(a, b RecentWorkspace) int { return b.OpenedAt.Compare(a.OpenedAt) })
		if len(recent) > 20 {
			recent = recent[:20]
		}
		s.Recent[id] = recent
		s.LastBackend = id
		return nil
	})
}
