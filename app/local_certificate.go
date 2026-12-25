package app

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"slices"
	"time"

	"crude/core/remoteconn"
	"crude/core/remotelink"
)

const localRenewBefore = 30 * 24 * time.Hour

// Store the leaf and its separate TLS key in one atomic, owner-only document.
// A private key or a certificate path never needs to enter Settings.
type localCertificate struct {
	Version int    `json:"version"`
	Leaf    []byte `json:"leaf"`
	Key     []byte `json:"key"`
}

func certificateDigest(cert *tls.Certificate) string {
	return fmt.Sprintf("%X", sha256.Sum256(cert.Certificate[0]))
}

func (h *coreRemote) prepareLocalHTTPS(policy *webPolicy, extra ...string) error {
	u, err := url.Parse(policy.address)
	if err != nil {
		return err
	}
	name := u.Hostname()
	file, err := remoteconn.OpenPrivateFile(filepath.Join(h.dir, "local-https.json"))
	if err != nil {
		return err
	}
	load := func() (*tls.Certificate, error) {
		ctx, cancel := context.WithTimeout(h.ctx, 10*time.Second)
		defer cancel()
		return loadLocalCertificate(ctx, file, h.access.Identity(), name, time.Now(), extra...)
	}
	cert, err := load()
	if err != nil {
		return fmt.Errorf("prepare local HTTPS: %w", err)
	}
	policy.digest = certificateDigest(cert)
	policy.certificate = &certificateSource{cert: cert, checked: time.Now(), renew: func() (*tls.Certificate, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.closed || len(h.web) == 0 || slices.ContainsFunc(h.web, func(e *webEndpoint) bool { return e.failed }) || h.policy.Load() != policy || h.pending != nil {
			return nil, net.ErrClosed
		}
		next, err := load()
		if err == nil {
			h.access.PublishEndpoint(policy.address, certificateDigest(next), nil, policy.alternates...)
		}
		return next, err
	}}
	return nil
}

func loadLocalCertificate(ctx context.Context, file *remoteconn.PrivateFile, id *remotelink.Identity, name string, now time.Time, extra ...string) (*tls.Certificate, error) {
	var cert *tls.Certificate
	err := file.Update(ctx, func(raw []byte) ([]byte, error) {
		if raw != nil {
			var doc localCertificate
			if remoteconn.DecodeDocument(raw, &doc) != nil || doc.Version != 1 {
				return nil, errors.New("invalid local certificate file")
			}
			leaf, err := x509.ParseCertificate(doc.Leaf)
			if err != nil {
				return nil, errors.New("invalid local certificate")
			}
			key, err := x509.ParsePKCS1PrivateKey(doc.Key)
			if err != nil || !key.PublicKey.Equal(leaf.PublicKey) || key.N.BitLen() < 2048 || !remotelink.BoundCertificate(leaf, id.Public().Fingerprint()) {
				return nil, errors.New("the local certificate does not match this host")
			}
			covers := len(leaf.IPAddresses)+len(leaf.DNSNames) == 1+len(extra) && leaf.VerifyHostname(name) == nil &&
				!slices.ContainsFunc(extra, func(host string) bool { return leaf.VerifyHostname(host) != nil })
			if covers && !now.Before(leaf.NotBefore) && leaf.NotAfter.Sub(now) >= localRenewBefore {
				cert = &tls.Certificate{Certificate: [][]byte{doc.Leaf}, Leaf: leaf, PrivateKey: key}
				return nil, nil
			}
		}
		// RSA/SHA-256 and IP SANs work with older TLS 1.2 ECDHE clients. The
		// server never enables legacy TLS, RSA key exchange or a signing CA.
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, err
		}
		expires := now.Add(365 * 24 * time.Hour)
		binding, err := id.BindCertificate(&key.PublicKey, expires)
		if err != nil {
			return nil, err
		}
		tmpl := &x509.Certificate{
			Subject:               pkix.Name{CommonName: name},
			NotBefore:             now.Add(-5 * time.Minute),
			NotAfter:              expires,
			KeyUsage:              x509.KeyUsageDigitalSignature,
			ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			BasicConstraintsValid: true,
			ExtraExtensions:       []pkix.Extension{binding},
		}
		if ip := net.ParseIP(name); ip != nil {
			tmpl.IPAddresses = []net.IP{ip}
		} else {
			tmpl.DNSNames = []string{name}
		}
		for _, host := range extra {
			tmpl.IPAddresses = append(tmpl.IPAddresses, net.ParseIP(host))
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			return nil, err
		}
		leaf, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, err
		}
		cert = &tls.Certificate{Certificate: [][]byte{der}, Leaf: leaf, PrivateKey: key}
		return json.Marshal(localCertificate{Version: 1, Leaf: der, Key: x509.MarshalPKCS1PrivateKey(key)})
	})
	return cert, err
}
