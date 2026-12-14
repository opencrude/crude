package remotelink

import (
	"bytes"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
)

// SeedSize is the size of a stored identity secret.
const SeedSize = ed25519.SeedSize + mldsa.PrivateKeySize

const (
	identityVersion = 1
	mldsaPublicSize = 1952 // ML-DSA-65 public key encoding
	mldsaSignSize   = 3309 // ML-DSA-65 signature
	publicSize      = 1 + ed25519.PublicKeySize + mldsaPublicSize
	signatureSize   = ed25519.SignatureSize + mldsaSignSize
	signContext     = "crude remote link v1"
)

var errIdentity = errors.New("remotelink: invalid identity")

// Identity is a long-term signing identity of a core or a device. Both of its
// keys sign every handshake, so the identity holds while either algorithm does.
type Identity struct {
	seed   [SeedSize]byte
	ed     ed25519.PrivateKey
	ml     *mldsa.PrivateKey
	public PublicIdentity
}

// NewIdentity makes a fresh random identity.
func NewIdentity() (*Identity, error) {
	seed := make([]byte, SeedSize)
	_, _ = rand.Read(seed)
	return IdentityFromSeed(seed)
}

// IdentityFromSeed restores an identity from its stored secret.
func IdentityFromSeed(seed []byte) (*Identity, error) {
	if len(seed) != SeedSize {
		return nil, errIdentity
	}
	id := &Identity{}
	copy(id.seed[:], seed)
	id.ed = ed25519.NewKeyFromSeed(id.seed[:ed25519.SeedSize])
	ml, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), id.seed[ed25519.SeedSize:])
	if err != nil {
		return nil, fmt.Errorf("remotelink: ML-DSA key: %w", err)
	}
	id.ml = ml
	raw := make([]byte, 0, publicSize)
	raw = append(raw, identityVersion)
	raw = append(raw, id.ed.Public().(ed25519.PublicKey)...)
	raw = append(raw, ml.PublicKey().Bytes()...)
	if len(raw) != publicSize {
		return nil, errIdentity
	}
	id.public = PublicIdentity{raw: string(raw)}
	return id, nil
}

// Seed returns a copy of the identity secret for private storage.
func (id *Identity) Seed() []byte { return bytes.Clone(id.seed[:]) }

// Public returns the shareable half of the identity.
func (id *Identity) Public() PublicIdentity { return id.public }

func (id *Identity) sign(message []byte) ([]byte, error) {
	out := make([]byte, 0, signatureSize)
	out = append(out, ed25519.Sign(id.ed, append([]byte(signContext), message...))...)
	ml, err := id.ml.Sign(nil, message, &mldsa.Options{Context: signContext})
	if err != nil {
		return nil, err
	}
	if len(ml) != mldsaSignSize {
		return nil, errIdentity
	}
	return append(out, ml...), nil
}

// String hides the private keys from logs and %v output.
func (id *Identity) String() string { return "[remote identity redacted]" }

// GoString hides the private keys from %#v output.
func (id *Identity) GoString() string { return id.String() }

// PublicIdentity is the comparable public form of an Identity.
type PublicIdentity struct{ raw string }

// ParsePublicIdentity checks and decodes Bytes.
func ParsePublicIdentity(b []byte) (PublicIdentity, error) {
	if len(b) != publicSize || b[0] != identityVersion {
		return PublicIdentity{}, errIdentity
	}
	if _, err := mldsa.NewPublicKey(mldsa.MLDSA65(), b[1+ed25519.PublicKeySize:]); err != nil {
		return PublicIdentity{}, errIdentity
	}
	return PublicIdentity{raw: string(b)}, nil
}

// Bytes returns the stored encoding.
func (p PublicIdentity) Bytes() []byte { return []byte(p.raw) }

// IsZero reports a missing identity.
func (p PublicIdentity) IsZero() bool { return p.raw == "" }

// Fingerprint is a short, case-insensitive text form for display and pinning.
func (p PublicIdentity) Fingerprint() string {
	sum := sha256.Sum256([]byte(p.raw))
	return fingerprintEncoding.EncodeToString(sum[:20])
}

// DeviceID is the stable registry key of a paired device identity.
func (p PublicIdentity) DeviceID() string {
	sum := sha256.Sum256([]byte(p.raw))
	return base64.RawURLEncoding.EncodeToString(sum[:18])
}

var fingerprintEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

func (p PublicIdentity) verify(message, signature []byte) error {
	if p.IsZero() || len(signature) != signatureSize {
		return errIdentity
	}
	raw := []byte(p.raw)
	if !ed25519.Verify(ed25519.PublicKey(raw[1:1+ed25519.PublicKeySize]), append([]byte(signContext), message...), signature[:ed25519.SignatureSize]) {
		return errIdentity
	}
	ml, err := mldsa.NewPublicKey(mldsa.MLDSA65(), raw[1+ed25519.PublicKeySize:])
	if err != nil {
		return errIdentity
	}
	if mldsa.Verify(ml, message, signature[ed25519.SignatureSize:], &mldsa.Options{Context: signContext}) != nil {
		return errIdentity
	}
	return nil
}
