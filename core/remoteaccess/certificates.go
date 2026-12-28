package remoteaccess

import (
	"cmp"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/sukujgrg/go-certstore"

	"crude/core/coreprotocol"
	"crude/types/usertext"
)

// Keep a token module open while any prepared or active listener uses it.
// Opening an already initialized NSS module can fail or disrupt its sessions.
type systemStores struct {
	mu   sync.Mutex
	open map[string]*storeLease
}
type storeLease struct {
	store certstore.Store
	refs  int
}
type storeSource struct {
	name    string
	options []certstore.Option
}

func storeSources() []storeSource {
	switch runtime.GOOS {
	case "windows":
		return []storeSource{{"Current user", []certstore.Option{certstore.WithWindowsStoreLocation(certstore.WindowsStoreCurrentUser)}}, {"Local machine", []certstore.Option{certstore.WithWindowsStoreLocation(certstore.WindowsStoreLocalMachine)}}}
	case "darwin":
		return []storeSource{{name: "Keychain"}}
	case "linux":
		var sources []storeSource
		// Only platform modules, never a library path from a project or a peer.
		// NSS uses the desktop user's database, not Crude's private data root.
		dirs := []string{"/usr/lib/x86_64-linux-gnu", "/usr/lib/aarch64-linux-gnu", "/usr/lib64", "/usr/lib", "/usr/lib/arm-linux-gnueabihf", "/usr/lib/i386-linux-gnu"}
		module := func(name string) string {
			for _, dir := range dirs {
				p := filepath.Join(dir, name)
				if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
					return p
				}
			}
			return ""
		}
		if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
			profile := filepath.Join(home, ".pki", "nssdb")
			if lib := module("libsoftokn3.so"); lib != "" {
				if _, err := os.Stat(filepath.Join(profile, "cert9.db")); err == nil {
					sources = append(sources, storeSource{"NSS", []certstore.Option{certstore.WithNSSModule(lib), certstore.WithNSSProfileDir(profile)}})
				}
			}
		}
		if lib := module("p11-kit-proxy.so"); lib != "" {
			sources = append(sources, storeSource{"PKCS#11", []certstore.Option{certstore.WithPKCS11Module(lib)}})
		}
		return sources
	}
	return nil
}

func (s *systemStores) acquire(ctx context.Context, source storeSource) (certstore.Store, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	lease := s.open[source.name]
	if lease == nil {
		store, err := certstore.Open(ctx, source.options...)
		if err != nil {
			return nil, nil, err
		}
		lease = &storeLease{store: store}
		if s.open == nil {
			s.open = make(map[string]*storeLease)
		}
		s.open[source.name] = lease
	}
	lease.refs++
	return lease.store, sync.OnceFunc(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		lease.refs--
		if lease.refs == 0 {
			lease.store.Close()
			delete(s.open, source.name)
		}
	}), nil
}

func displayName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return -1
		}
		return r
	}, name)
}

func describeCertificate(leaf *x509.Certificate, store string, now time.Time) coreprotocol.RemoteCertificate {
	item := coreprotocol.RemoteCertificate{ID: fmt.Sprintf("%X", sha256.Sum256(leaf.Raw)), Store: store, Name: displayName(leaf.Subject.CommonName), Issuer: displayName(leaf.Issuer.CommonName), ValidFrom: leaf.NotBefore, Expires: leaf.NotAfter, Algorithm: leaf.PublicKeyAlgorithm.String()}
	for _, name := range leaf.DNSNames {
		item.Names = append(item.Names, displayName(name))
	}
	for _, ip := range leaf.IPAddresses {
		item.Names = append(item.Names, ip.String())
	}
	if item.Name == "" {
		if len(item.Names) > 0 {
			item.Name = item.Names[0]
		} else {
			item.Name = "Unnamed certificate"
		}
	}
	if item.Issuer == "" {
		item.Issuer = displayName(leaf.Issuer.String())
	}
	switch key := leaf.PublicKey.(type) {
	case *rsa.PublicKey:
		item.Algorithm = fmt.Sprintf("RSA %d", key.N.BitLen())
		if key.N.BitLen() < 2048 {
			item.Problem = "The RSA key is too short."
		}
	case *ecdsa.PublicKey:
		item.Algorithm = "ECDSA " + key.Curve.Params().Name
	default:
		item.Problem = "This key type is not supported."
	}
	switch {
	case now.Before(leaf.NotBefore):
		item.Problem = "Not valid yet."
	case !now.Before(leaf.NotAfter):
		item.Problem = "Expired. Choose a renewed certificate."
	case leaf.IsCA || leaf.KeyUsage != 0 && leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 || len(leaf.ExtKeyUsage)+len(leaf.UnknownExtKeyUsage) > 0 && !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageServerAuth) && !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageAny):
		item.Problem = "Not valid for an HTTPS server."
	case len(item.Names) == 0:
		item.Problem = "No host names or IP addresses."
	}
	return item
}

// Certificates reads public metadata only on an explicit local browse action.
func (s *Authority) Certificates(ctx context.Context) (coreprotocol.RemoteCertificates, error) {
	var out coreprotocol.RemoteCertificates
	seen := make(map[string]bool)
	var unavailable []string
	for _, src := range storeSources() {
		store, release, err := s.stores.acquire(ctx, src)
		if err == nil {
			var ids []certstore.Identity
			ids, err = store.Identities(ctx)
			for _, id := range ids {
				leaf, e := id.Certificate(ctx)
				id.Close()
				if e != nil || leaf == nil || leaf.IsCA {
					continue
				}
				item := describeCertificate(leaf, src.name, time.Now())
				if !seen[item.ID] {
					out.Items = append(out.Items, item)
					seen[item.ID] = true
				}
			}
			release()
		}
		if ctx.Err() != nil {
			return coreprotocol.RemoteCertificates{}, ctx.Err()
		}
		if err != nil && !errors.Is(err, certstore.ErrIdentityNotFound) {
			unavailable = append(unavailable, src.name)
		}
	}
	slices.SortFunc(out.Items, func(a, b coreprotocol.RemoteCertificate) int {
		return cmp.Or(cmp.Compare(a.Problem, b.Problem), cmp.Compare(a.Name, b.Name), b.Expires.Compare(a.Expires), cmp.Compare(a.ID, b.ID))
	})
	if len(unavailable) > 0 {
		out.Notice = "Cannot read " + strings.Join(unavailable, ", ") + ". Unlock the store or ask for access, then refresh."
	}
	return out, nil
}

// Give the library only the exact reviewed identity; never rank same-name
// certificates or allow another store entry to replace a missing leaf.
type exactIdentity struct{ certstore.Identity }

func (i exactIdentity) Identities(context.Context) ([]certstore.Identity, error) {
	return []certstore.Identity{i.Identity}, nil
}

// SystemCertificate resolves a saved leaf again under the core's normal account.
// Its signer stays in the native store. The policy owner releases it on abort,
// replacement or shutdown. No trust store or key permissions are changed.
func (s *Authority) SystemCertificate(ctx context.Context, digest, address string) (*tls.Certificate, func(), error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" {
		return nil, nil, errors.New("use an HTTPS public address for a system certificate")
	}
	for _, src := range storeSources() {
		store, release, err := s.stores.acquire(ctx, src)
		if err != nil {
			continue
		}
		ids, err := store.Identities(ctx)
		if err != nil {
			release()
			continue
		}
		var chosen certstore.Identity
		for _, id := range ids {
			leaf, e := id.Certificate(ctx)
			if e == nil && leaf != nil && chosen == nil && strings.EqualFold(fmt.Sprintf("%X", sha256.Sum256(leaf.Raw)), digest) {
				chosen = id
			} else {
				id.Close()
			}
		}
		if chosen == nil {
			release()
			continue
		}
		cert, err := openServerIdentity(ctx, chosen, u.Hostname())
		if err != nil {
			release()
			return nil, nil, err
		}
		return cert, sync.OnceFunc(func() { _ = certstore.CloseSigner(cert.PrivateKey.(crypto.Signer)); release() }), nil
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	return nil, nil, errors.New("cannot open the selected certificate. Unlock the store or choose another certificate")
}

func openServerIdentity(ctx context.Context, id certstore.Identity, host string) (*tls.Certificate, error) {
	defer id.Close()
	leaf, err := id.Certificate(ctx)
	if err != nil {
		return nil, usertext.InputError("Crude cannot read this certificate. Refresh the list.")
	}
	item := describeCertificate(leaf, "", time.Now())
	if item.Problem != "" {
		return nil, usertext.InputError(usertext.Sentence(item.Problem))
	}
	if leaf.VerifyHostname(host) != nil {
		return nil, usertext.InputError("This certificate does not cover the address. Choose a matching certificate or change the public address.")
	}
	cert, err := certstore.FindTLSCertificate(ctx, exactIdentity{id}, certstore.SelectOptions{RequireCurrentlyValid: true})
	if err != nil {
		return nil, errors.New("cannot use this private key. Ask the administrator to grant this account signing access or choose another certificate")
	}
	return cert, nil
}
