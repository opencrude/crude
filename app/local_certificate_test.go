package app

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/core/coreclient"
	"crude/core/remoteconn"
	"crude/core/remotelink"
)

func TestCoreRemoteHTTPSRejectsOldHTTPConnection(t *testing.T) {
	s := remoteHostSettings(t, true)
	h, _ := remoteHostFixture(t, s)
	client := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	// Ask for a file that every build embeds. The page itself answers 503
	// in a build without the browser client bundle.
	page := func() int {
		resp, err := client.Get("http://" + s.RemoteListenAddress + "/crude.css")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode
	}
	if status := page(); status != http.StatusOK {
		t.Fatalf("loopback HTTP: %d", status)
	}
	s.RemoteCertificateFile, s.RemoteKeyFile, _ = remoteWriteCertificate(t, t.TempDir(), "server")
	remoteHostApply(t, h, s)
	if status := page(); status != http.StatusBadRequest {
		t.Fatalf("old HTTP connection after switching to HTTPS: %d", status)
	}
}

func TestCoreRemoteAutomaticHTTPS(t *testing.T) {
	// Exercise the real TLS listener and both native dials without exposing a
	// pairing window on the developer's network.
	s := remoteHostSettings(t, false)
	h, _ := remoteHostFixture(t, s)
	s.RemoteAccessEnabled = true
	change, err := h.Prepare(s)
	if err != nil {
		t.Fatal(err)
	}
	change.policy.address = "https://" + s.RemoteListenAddress + "/"
	if err := h.prepareLocalHTTPS(change.policy); err != nil {
		t.Fatal(err)
	}
	if err := change.Commit(); err != nil {
		t.Fatal(err)
	}
	v, err := h.access.View(t.Context())
	if err != nil || v.CertificateSHA256 == "" {
		t.Fatalf("no certificate fingerprint: %v", err)
	}
	address, _, _ := strings.Cut(v.URL, "#")
	cert := change.policy.certificate.current()
	leaf := cert.Leaf
	if leaf.IsCA || leaf.SignatureAlgorithm != x509.SHA256WithRSA || leaf.VerifyHostname("127.0.0.1") != nil || leaf.VerifyHostname("other.example") == nil || fmt.Sprintf("%X", sha256.Sum256(leaf.Raw)) != v.CertificateSHA256 {
		t.Fatal("incorrect certificate or browser fingerprint")
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	for _, version := range []uint16{tls.VersionTLS11, tls.VersionTLS12, tls.VersionTLS13} {
		conn, err := tls.Dial("tcp", s.RemoteListenAddress, &tls.Config{RootCAs: roots, MinVersion: version, MaxVersion: version, CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256}})
		if conn != nil {
			conn.Close()
		}
		if (err == nil) != (version >= tls.VersionTLS12) {
			t.Fatalf("TLS version %d: %v", version, err)
		}
	}
	identity := remotePairDevice(t, h, address, "Test phone")
	remoteHostSession(t, h, address, identity)
	for _, pin := range []string{"", identity.Public().Fingerprint()} {
		_, _, err := coreclient.DialLink(t.Context(), address, remotelink.ClientConfig{Identity: identity, CoreFingerprint: pin})
		if _, ok := errors.AsType[*tls.CertificateVerificationError](err); !ok {
			t.Fatalf("missing or wrong pin did not fail TLS: %v", err)
		}
	}
}

func TestLocalCertificateLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	path := filepath.Join(dir, "local-https.json")
	file, err := remoteconn.OpenPrivateFile(path)
	if err != nil {
		t.Fatal(err)
	}
	id, err := remotelink.NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	load := func(host string, at time.Time) *tls.Certificate {
		cert, err := loadLocalCertificate(t.Context(), file, id, host, at)
		if err != nil {
			t.Fatal(err)
		}
		if !remotelink.BoundCertificate(cert.Leaf, id.Public().Fingerprint()) || cert.Leaf.VerifyHostname(host) != nil {
			t.Fatal("wrong host binding")
		}
		return cert
	}
	host := "192.168.10.8"
	first := load(host, now)
	if got := load(host, now.Add(time.Hour)); certificateDigest(got) != certificateDigest(first) {
		t.Fatal("unnecessary certificate rotation")
	}
	second := load(host, first.Leaf.NotAfter.Add(-time.Hour))
	if certificateDigest(second) == certificateDigest(first) {
		t.Fatal("no renewal")
	}
	third := load("fd00::7", second.Leaf.NotBefore.Add(time.Hour))
	if certificateDigest(second) == certificateDigest(third) {
		t.Fatal("SAN not renewed")
	}
	if err := os.WriteFile(path, []byte(`{"version":99}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadLocalCertificate(t.Context(), file, id, host, now); err == nil {
		t.Fatal("overwrote unknown private storage")
	}
}

func TestCoreRemoteNativeCertificate(t *testing.T) {
	home := os.Getenv("CRUDE_TEST_NSS_HOME")
	if home == "" {
		t.Skip("requires an isolated NSS fixture")
	}
	t.Setenv("HOME", home)
	settings := remoteHostSettings(t, false)
	h, _ := remoteHostFixture(t, settings)
	inventory, err := h.access.Certificates(t.Context())
	if err != nil || len(inventory.Items) != 1 {
		t.Fatalf("read test store: %v", err)
	}
	settings.RemoteCertificateID = inventory.Items[0].ID
	settings.RemoteAccessEnabled = true
	remoteHostApply(t, h, settings)
	initial := h.policy.Load()
	if initial == nil || initial.release == nil || initial.certificate == nil || certificateDigest(initial.certificate.current()) != settings.RemoteCertificateID {
		t.Fatal("wrong native identity")
	}
	bad := settings
	bad.RemoteCertificateID = strings.Repeat("FF", 32)
	if _, err := h.Prepare(bad); err == nil || h.policy.Load() != initial {
		t.Fatal("a missing certificate changed the active listener")
	}
	change, err := h.Prepare(settings)
	if err != nil {
		t.Fatal(err)
	}
	change.Abort()
	pool := x509.NewCertPool()
	pool.AddCert(initial.certificate.current().Leaf)
	conn, err := tls.Dial("tcp", settings.RemoteListenAddress, &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	settings.RemoteAccessEnabled = false
	remoteHostApply(t, h, settings)
	if h.policy.Load() != nil {
		t.Fatal("disabled policy retained native signer")
	}
}
