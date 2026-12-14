package remotelink

import (
	"context"
	"testing"
)

// FuzzAccept feeds arbitrary device messages to the core side.
func FuzzAccept(f *testing.F) {
	core := mustIdentity(f)
	device := mustIdentity(f)
	payload := devicePayload{share: make([]byte, x25519Size), identity: device.Public(), nonce: make([]byte, nonceSize)}
	f.Add(append([]byte{msgHello, linkVersion, modeConnect}, commitment(payload.encode())...), []byte{msgDevice})
	f.Add([]byte{msgHello, linkVersion, modePair}, append([]byte{msgDevice}, payload.encode()...))
	f.Fuzz(func(t *testing.T, hello, deviceMsg []byte) {
		host := newTestHost()
		host.open = true
		d, c := carrierPair()
		d.out <- hello
		d.out <- deviceMsg
		_ = d.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if link, _, err := Accept(ctx, c, core, host); err == nil {
			t.Fatalf("accepted a forged handshake: %v", link)
		}
	})
}

// FuzzRecord feeds arbitrary records to an established link.
func FuzzRecord(f *testing.F) {
	f.Add([]byte{tagRecord, 1, 2, 3})
	f.Fuzz(func(t *testing.T, msg []byte) {
		a, b := carrierPair()
		l := newLink(a, make([]byte, 32), make([]byte, 32))
		b.out <- msg
		_ = b.Close()
		if _, err := l.Read(make([]byte, 64)); err == nil {
			t.Fatal("a forged record decrypted")
		}
	})
}
