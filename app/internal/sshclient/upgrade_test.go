package sshclient

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"crude/core/coreprotocol"
	"crude/core/corewire"
)

func TestSSHUpgradeAddressesAndTrust(t *testing.T) {
	for _, test := range []struct{ in, out string }{
		{"0.0.0.0:4444", "alias:4444"}, {"[::]:5555", "alias:5555"}, {"127.0.0.1:4444", "127.0.0.1:4444"}, {"", ""},
	} {
		got, err := DirectAddress(test.in, "alias")
		if err != nil || got != test.out {
			t.Fatalf("%q => %q %v", test.in, got, err)
		}
	}
	for _, address := range []string{"host", "host:0", "host:99999"} {
		if _, err := DirectAddress(address, "alias"); err == nil {
			t.Fatal("invalid address accepted", address)
		}
	}
	if _, err := sshDirectDialer("alias", coreprotocol.RemoteSSHBootstrapResult{}); err == nil {
		t.Fatal("missing trusted pin accepted")
	}
}

func TestSSHUpgradeBlockedUDPUsesPinnedTLSAndSSHOnLoss(t *testing.T) {
	identity, err := corewire.LoadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l, err := corewire.ListenTLS("127.0.0.1:0", identity)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	fallbacks := 0
	fallback := func(context.Context) (corewire.Conn, error) {
		fallbacks++
		return nil, errors.New("verified SSH fallback")
	}
	bootstrap := coreprotocol.RemoteSSHBootstrapResult{Credential: coreprotocol.RemoteCredential{Fingerprint: identity.Fingerprint}, QUICAddress: "127.0.0.1:1", TLSAddress: l.Addr().String()}
	direct, err := sshDirectDialer("alias", bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	dial := sshUpgradeDialer(direct, fallback)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	conn, err := dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if conn.Carrier() != corewire.CarrierTCP || fallbacks != 0 {
		t.Fatalf("carrier=%s fallback=%d", conn.Carrier(), fallbacks)
	}
	_ = conn.Close()
	_ = l.Close()
	if _, err := dial(ctx); err == nil || !strings.Contains(err.Error(), "verified SSH fallback") || fallbacks != 1 {
		t.Fatalf("lost direct endpoint fallback=%d err=%v", fallbacks, err)
	}
}

func TestSSHUpgradePinMismatchNeverAdmitsDirect(t *testing.T) {
	identity, err := corewire.LoadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l, err := corewire.ListenTLS("127.0.0.1:0", identity)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	calls := 0
	direct, err := sshDirectDialer("alias", coreprotocol.RemoteSSHBootstrapResult{Credential: coreprotocol.RemoteCredential{Fingerprint: strings.Repeat("a", 64)}, TLSAddress: l.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	dial := sshUpgradeDialer(direct, func(context.Context) (corewire.Conn, error) { calls++; return nil, errors.New("SSH") })
	if conn, err := dial(t.Context()); err == nil || conn != nil || calls != 1 {
		t.Fatal("pin mismatch admitted", err)
	}
}
