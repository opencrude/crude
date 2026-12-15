package remoteaccess

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"os"
	"testing"
	"time"
)

// Run with a disposable user NSS database containing the 127.0.0.1 test leaf.
func TestSystemCertificateNSS(t *testing.T) {
	home := os.Getenv("CRUDE_TEST_NSS_HOME")
	if home == "" {
		t.Skip("requires an isolated NSS fixture")
	}
	t.Setenv("HOME", home)
	a := &Authority{}
	list, err := a.Certificates(t.Context())
	if err != nil || len(list.Items) != 1 || list.Items[0].Name != "Test host" {
		t.Fatalf("NSS: count %d, %s, %v", len(list.Items), list.Notice, err)
	}
	id := list.Items[0].ID
	if _, _, err := a.SystemCertificate(t.Context(), id, "https://wrong.example/"); err == nil {
		t.Fatal("wrong host")
	}
	cert, release, err := a.SystemCertificate(t.Context(), id, "https://127.0.0.1/")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := a.Certificates(t.Context()); err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert.Leaf)
	s, c := net.Pipe()
	defer s.Close()
	defer c.Close()
	if err := s.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	server := tls.Server(s, &tls.Config{Certificates: []tls.Certificate{*cert}, MinVersion: tls.VersionTLS12})
	client := tls.Client(c, &tls.Config{ServerName: "127.0.0.1", RootCAs: roots, MinVersion: tls.VersionTLS12})
	done := make(chan error, 1)
	go func() { done <- server.Handshake() }()
	if err := client.Handshake(); err != nil {
		t.Error(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
