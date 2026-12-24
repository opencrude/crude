package remotelink

import (
	"context"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// The handshake has four messages. The device commits to its key share,
// identity, nonce and name before it sees the core's values, and reveals them
// only after. Everything that feeds the emoji string is fixed before either
// side can see what the other side will show, so an attacker in the middle
// cannot search for a matching string: each attempt is one guess in 2^24.
//
//	1 device → core   version, mode, commitment
//	2 core → device   X25519 share, ML-KEM-768 key, nonce, core identity
//	3 device → core   revealed share, identity, nonce, name; ML-KEM ciphertext;
//	                  device signature over messages 1-3
//	4 core → device   core signature over messages 1-3
//
// The session keys come from both shared secrets and the transcript, so the
// link stays private while either X25519 or ML-KEM holds. The ML-KEM
// ciphertext is chosen after the core's key is seen, so it is in the keys and
// the signatures but never in the emoji string.

const (
	linkVersion byte = 1

	msgHello           byte = 1
	msgCore            byte = 2
	msgDevice          byte = 3
	msgCoreAuth        byte = 4
	msgRefused         byte = 0x7f
	modeConnect        byte = 1
	modePair           byte = 2
	nonceSize               = 32
	commitSize              = 32
	maxDeviceName           = 64
	handshakeTime           = 20 * time.Second
	x25519Size              = 32
	helloSize               = 3 + commitSize
	coreMessageSize         = 1 + x25519Size + mlkem.EncapsulationKeySize768 + nonceSize + publicSize
	deviceMinimumSize       = 1 + x25519Size + publicSize + nonceSize + 1 + mlkem.CiphertextSize768 + signatureSize
	coreAuthSize            = 1 + signatureSize
	pairResultAccepted      = 1
	pairResultRejected      = 2
)

// Refusal codes that a core sends instead of completing a handshake.
const (
	CodeUnknownDevice  = "unknown_device"
	CodePairingClosed  = "pairing_closed"
	CodePairingRefused = "pairing_refused"
	CodeVersion        = "version"
	CodeBusy           = "busy"
)

// RefusedError is a core's typed refusal.
type RefusedError struct{ Code, Message string }

func (e *RefusedError) Error() string { return "remotelink: core refused: " + e.Message }

var (
	errHandshake = errors.New("remotelink: malformed handshake")
	// ErrCoreIdentity reports a core whose identity is not the pinned one.
	ErrCoreIdentity = errors.New("remotelink: the core's identity changed; someone may be intercepting the connection")
	// ErrPairingMismatch reports a person who said the emoji differ.
	ErrPairingMismatch = errors.New("remotelink: pairing cancelled because the emoji did not match")
)

type transcript struct{ h []byte }

func (t *transcript) add(b []byte) { t.h = append(t.h, b...) }
func (t *transcript) sum(label string) []byte {
	s := sha256.New()
	s.Write([]byte(label))
	s.Write(t.h)
	return s.Sum(nil)
}

// devicePayload is the committed part of message 3.
type devicePayload struct {
	share    []byte
	identity PublicIdentity
	nonce    []byte
	name     string
}

func (p devicePayload) encode() []byte {
	out := make([]byte, 0, x25519Size+publicSize+nonceSize+1+len(p.name))
	out = append(out, p.share...)
	out = append(out, p.identity.Bytes()...)
	out = append(out, p.nonce...)
	out = append(out, byte(len(p.name)))
	return append(out, p.name...)
}

func commitment(payload []byte) []byte {
	sum := sha256.Sum256(append([]byte("crude link commit v1"), payload...))
	return sum[:]
}

// sasInput holds message 1, message 2 and the revealed device payload; all of
// them were fixed before the device saw the core's values or the core saw the
// device's values.
func sasInput(hello, core, payload []byte) []byte {
	out := make([]byte, 0, len(hello)+len(core)+len(payload))
	out = append(out, hello...)
	out = append(out, core...)
	return append(out, payload...)
}

func sessionKeys(secret, salt []byte) (deviceToCore, coreToDevice []byte) {
	prk, err := hkdf.Extract(sha256.New, secret, salt)
	if err != nil {
		panic(err)
	}
	d2c, err := hkdf.Expand(sha256.New, prk, "crude link device to core v1", 32)
	if err != nil {
		panic(err)
	}
	c2d, err := hkdf.Expand(sha256.New, prk, "crude link core to device v1", 32)
	if err != nil {
		panic(err)
	}
	clear(prk)
	return d2c, c2d
}

// ValidDeviceName reports whether name can label a device in a pairing.
func ValidDeviceName(name string) bool {
	if len(name) > maxDeviceName || !utf8.ValidString(name) || strings.TrimSpace(name) == "" {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func refusal(code, message string) []byte {
	code, message = truncateText(code, 64), truncateText(message, 512)
	out := []byte{msgRefused, byte(len(code))}
	out = append(out, code...)
	return append(out, message...)
}

// truncateText shortens s to at most n bytes without splitting a character,
// because the peer refuses text that is not valid UTF-8.
func truncateText(s string, n int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func parseRefusal(b []byte) error {
	if len(b) < 2 || b[0] != msgRefused || int(b[1]) > len(b)-2 {
		return errHandshake
	}
	code := string(b[2 : 2+int(b[1])])
	message := string(b[2+int(b[1]):])
	if !utf8.ValidString(code) || !utf8.ValidString(message) {
		return errHandshake
	}
	return &RefusedError{Code: code, Message: message}
}

// Comparison is the host authenticated by this handshake and its fresh emoji.
// Never use a typed address or an unverified QR value as the displayed identity.
type Comparison struct {
	SAS
	HostFingerprint string
}

// ClientConfig describes one device connection.
type ClientConfig struct {
	Identity *Identity
	// Core is the pinned core identity of a paired device. A device may pin
	// the core by CoreFingerprint instead, as the core's pairing address and
	// a saved connection carry it.
	Core            PublicIdentity
	CoreFingerprint string
	// Pair asks the core owner to admit this device. Confirm shows the emoji.
	// Without a pin it also asks the person whether the core's screen shows
	// the same ones: nothing else proves which core this is. With a pin the
	// handshake proved it, so Confirm returns true at once, and only the owner
	// compares, to know that the request is from this device.
	Pair       bool
	DeviceName string
	Confirm    func(context.Context, Comparison) (bool, error)
}

// ClientResult describes the core that a link reached.
type ClientResult struct {
	Core     PublicIdentity
	DeviceID string
	Paired   bool
}

// Connect runs the device side of a handshake over carrier.
func Connect(ctx context.Context, carrier Carrier, config ClientConfig) (link *Link, result ClientResult, err error) {
	defer func() {
		if err != nil {
			_ = carrier.Close()
		}
	}()
	if config.Identity == nil {
		return nil, ClientResult{}, errors.New("remotelink: a device identity is required")
	}
	if config.Pair && (config.Confirm == nil || !ValidDeviceName(config.DeviceName)) {
		return nil, ClientResult{}, errors.New("remotelink: pairing needs a device name and a confirmation step")
	}
	if !config.Pair && config.Core.IsZero() && config.CoreFingerprint == "" {
		return nil, ClientResult{}, errors.New("remotelink: connect needs the paired core identity")
	}
	hctx, cancel := context.WithTimeout(ctx, handshakeTime)
	defer cancel()
	share, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, ClientResult{}, err
	}
	payload := devicePayload{share: share.PublicKey().Bytes(), identity: config.Identity.Public(), nonce: make([]byte, nonceSize)}
	_, _ = rand.Read(payload.nonce)
	mode := modeConnect
	if config.Pair {
		mode, payload.name = modePair, config.DeviceName
	}
	payloadBytes := payload.encode()
	hello := append([]byte{msgHello, linkVersion, mode}, commitment(payloadBytes)...)
	var t transcript
	t.add(hello)
	if err := carrier.WriteMessage(hctx, hello); err != nil {
		return nil, ClientResult{}, err
	}
	coreMsg, err := carrier.ReadMessage(hctx)
	if err != nil {
		return nil, ClientResult{}, err
	}
	if len(coreMsg) > 0 && coreMsg[0] == msgRefused {
		return nil, ClientResult{}, parseRefusal(coreMsg)
	}
	if len(coreMsg) != coreMessageSize || coreMsg[0] != msgCore {
		return nil, ClientResult{}, errHandshake
	}
	t.add(coreMsg)
	rest := coreMsg[1:]
	coreShare, rest := rest[:x25519Size], rest[x25519Size:]
	encapsulation, rest := rest[:mlkem.EncapsulationKeySize768], rest[mlkem.EncapsulationKeySize768:]
	rest = rest[nonceSize:]
	coreIdentity, err := ParsePublicIdentity(rest)
	if err != nil {
		return nil, ClientResult{}, errHandshake
	}
	if !config.Core.IsZero() && coreIdentity != config.Core {
		return nil, ClientResult{}, ErrCoreIdentity
	}
	if config.CoreFingerprint != "" && subtle.ConstantTimeCompare([]byte(coreIdentity.Fingerprint()), []byte(config.CoreFingerprint)) != 1 {
		return nil, ClientResult{}, ErrCoreIdentity
	}
	corePublic, err := ecdh.X25519().NewPublicKey(coreShare)
	if err != nil {
		return nil, ClientResult{}, errHandshake
	}
	classical, err := share.ECDH(corePublic)
	if err != nil {
		return nil, ClientResult{}, errHandshake
	}
	ek, err := mlkem.NewEncapsulationKey768(encapsulation)
	if err != nil {
		return nil, ClientResult{}, errHandshake
	}
	quantum, ciphertext := ek.Encapsulate()
	deviceMsg := append([]byte{msgDevice}, payloadBytes...)
	deviceMsg = append(deviceMsg, ciphertext...)
	t.add(deviceMsg)
	signature, err := config.Identity.sign(t.sum("crude link device signature v1"))
	if err != nil {
		return nil, ClientResult{}, err
	}
	deviceMsg = append(deviceMsg, signature...)
	if err := carrier.WriteMessage(hctx, deviceMsg); err != nil {
		return nil, ClientResult{}, err
	}
	authMsg, err := carrier.ReadMessage(hctx)
	if err != nil {
		return nil, ClientResult{}, err
	}
	if len(authMsg) > 0 && authMsg[0] == msgRefused {
		return nil, ClientResult{}, parseRefusal(authMsg)
	}
	if len(authMsg) != coreAuthSize || authMsg[0] != msgCoreAuth {
		return nil, ClientResult{}, errHandshake
	}
	t.add(signature)
	if coreIdentity.verify(t.sum("crude link core signature v1"), authMsg[1:]) != nil {
		return nil, ClientResult{}, ErrCoreIdentity
	}
	d2c, c2d := sessionKeys(append(classical, quantum...), t.sum("crude link keys v1"))
	link = newLink(carrier, d2c, c2d)
	clear(d2c)
	clear(c2d)
	result = ClientResult{Core: coreIdentity, DeviceID: config.Identity.Public().DeviceID()}
	if !config.Pair {
		return link, result, nil
	}
	sas := deriveSAS(sasInput(hello, coreMsg, payloadBytes))
	if err := confirmPairing(ctx, link, config.Confirm, Comparison{SAS: sas, HostFingerprint: coreIdentity.Fingerprint()}, result.DeviceID); err != nil {
		_ = carrier.Close()
		return nil, ClientResult{}, err
	}
	result.Paired = true
	return link, result, nil
}

// confirmPairing asks the person while it listens to the core, so an owner's
// refusal ends the question on the device at once.
func confirmPairing(ctx context.Context, link *Link, confirm func(context.Context, Comparison) (bool, error), comparison Comparison, deviceID string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type record struct {
		kind byte
		data []byte
		err  error
	}
	results := make(chan record, 1)
	go func() {
		kind, data, err := link.readRecord(ctx)
		results <- record{kind, data, err}
	}()
	type answer struct {
		ok  bool
		err error
	}
	answers := make(chan answer, 1)
	go func() {
		ok, err := confirm(ctx, comparison)
		answers <- answer{ok, err}
	}()
	var result record
	select {
	case result = <-results:
		// The core speaks first only to refuse.
	case a := <-answers:
		reply := byte(0)
		if a.err == nil && a.ok {
			reply = 1
		}
		werr := link.writeRecord(ctx, innerPairConfirm, []byte{reply})
		if a.err != nil {
			return a.err
		}
		if !a.ok {
			return ErrPairingMismatch
		}
		result = <-results
		if result.err != nil && werr != nil {
			return werr
		}
	}
	if result.err != nil {
		return result.err
	}
	if result.kind != innerPairResult || len(result.data) < 1 {
		return errHandshake
	}
	if result.data[0] != pairResultAccepted {
		if result.data[0] == pairResultRejected && len(result.data) > 1 {
			if refused := parseRefusal(result.data[1:]); refused != errHandshake {
				return refused
			}
		}
		return &RefusedError{Code: CodePairingRefused, Message: "the core owner did not approve this device"}
	}
	if string(result.data[1:]) != deviceID {
		return errHandshake
	}
	return nil
}

// PairRequest is a new device that waits for the core owner's decision.
type PairRequest struct {
	Identity PublicIdentity
	Name     string
	SAS      SAS
}

// Host is the core's admission owner.
type Host interface {
	// Device returns the registered device of an identity, or an error for an
	// unknown or revoked one.
	Device(ctx context.Context, identity PublicIdentity) (string, error)
	// PairingOpen reports whether the owner opened a pairing window.
	PairingOpen() bool
	// Pair shows the request to the owner and returns their decision. It must
	// return when ctx ends. A *RefusedError reaches the device with its code.
	Pair(ctx context.Context, request PairRequest) (bool, error)
	// Register stores an approved device and returns its ID, which must be
	// the identity's DeviceID: a device names itself the same way when it
	// pairs and every time it connects after.
	Register(ctx context.Context, identity PublicIdentity, name string) (string, error)
}

// Principal is the device that an accepted link authenticated.
type Principal struct {
	DeviceID string
	Identity PublicIdentity
	Name     string
	Paired   bool
}

// Accept runs the core side of a handshake over carrier.
func Accept(ctx context.Context, carrier Carrier, identity *Identity, host Host) (link *Link, principal Principal, err error) {
	defer func() {
		if err != nil {
			_ = carrier.Close()
		}
	}()
	hctx, cancel := context.WithTimeout(ctx, handshakeTime)
	defer cancel()
	refuse := func(code, message string) error {
		_ = carrier.WriteMessage(hctx, refusal(code, message))
		return &RefusedError{Code: code, Message: message}
	}
	hello, err := carrier.ReadMessage(hctx)
	if err != nil {
		return nil, Principal{}, err
	}
	if len(hello) != helloSize || hello[0] != msgHello {
		return nil, Principal{}, errHandshake
	}
	if hello[1] != linkVersion {
		return nil, Principal{}, refuse(CodeVersion, fmt.Sprintf("this core speaks link version %d", linkVersion))
	}
	mode := hello[2]
	if mode != modeConnect && mode != modePair {
		return nil, Principal{}, errHandshake
	}
	if mode == modePair && !host.PairingOpen() {
		return nil, Principal{}, refuse(CodePairingClosed, "pairing is not open on this core; open it from the core's Remote access settings")
	}
	var t transcript
	t.add(hello)
	share, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, Principal{}, err
	}
	dk, err := mlkem.GenerateKey768()
	if err != nil {
		return nil, Principal{}, err
	}
	nonce := make([]byte, nonceSize)
	_, _ = rand.Read(nonce)
	coreMsg := make([]byte, 0, coreMessageSize)
	coreMsg = append(coreMsg, msgCore)
	coreMsg = append(coreMsg, share.PublicKey().Bytes()...)
	coreMsg = append(coreMsg, dk.EncapsulationKey().Bytes()...)
	coreMsg = append(coreMsg, nonce...)
	coreMsg = append(coreMsg, identity.Public().Bytes()...)
	t.add(coreMsg)
	if err := carrier.WriteMessage(hctx, coreMsg); err != nil {
		return nil, Principal{}, err
	}
	deviceMsg, err := carrier.ReadMessage(hctx)
	if err != nil {
		return nil, Principal{}, err
	}
	if len(deviceMsg) < deviceMinimumSize || deviceMsg[0] != msgDevice {
		return nil, Principal{}, errHandshake
	}
	rest := deviceMsg[1:]
	var payload devicePayload
	payload.share, rest = rest[:x25519Size], rest[x25519Size:]
	if payload.identity, err = ParsePublicIdentity(rest[:publicSize]); err != nil {
		return nil, Principal{}, errHandshake
	}
	rest = rest[publicSize:]
	payload.nonce, rest = rest[:nonceSize], rest[nonceSize:]
	nameLen := int(rest[0])
	rest = rest[1:]
	if len(rest) != nameLen+mlkem.CiphertextSize768+signatureSize {
		return nil, Principal{}, errHandshake
	}
	payload.name, rest = string(rest[:nameLen]), rest[nameLen:]
	ciphertext, signature := rest[:mlkem.CiphertextSize768], rest[mlkem.CiphertextSize768:]
	if (mode == modeConnect && payload.name != "") || (mode == modePair && !ValidDeviceName(payload.name)) {
		return nil, Principal{}, errHandshake
	}
	payloadBytes := payload.encode()
	if subtle.ConstantTimeCompare(commitment(payloadBytes), hello[3:]) != 1 {
		return nil, Principal{}, errHandshake
	}
	t.add(deviceMsg[:len(deviceMsg)-signatureSize])
	if payload.identity.verify(t.sum("crude link device signature v1"), signature) != nil {
		return nil, Principal{}, errHandshake
	}
	principal = Principal{Identity: payload.identity, Name: payload.name}
	if mode == modeConnect {
		if principal.DeviceID, err = host.Device(ctx, payload.identity); err != nil {
			return nil, Principal{}, refuse(CodeUnknownDevice, "this device is not paired with this core, or it was removed")
		}
	} else if !host.PairingOpen() {
		return nil, Principal{}, refuse(CodePairingClosed, "the pairing window closed")
	}
	devicePublic, err := ecdh.X25519().NewPublicKey(payload.share)
	if err != nil {
		return nil, Principal{}, errHandshake
	}
	classical, err := share.ECDH(devicePublic)
	if err != nil {
		return nil, Principal{}, errHandshake
	}
	quantum, err := dk.Decapsulate(ciphertext)
	if err != nil {
		return nil, Principal{}, errHandshake
	}
	t.add(signature)
	coreSignature, err := identity.sign(t.sum("crude link core signature v1"))
	if err != nil {
		return nil, Principal{}, err
	}
	if err := carrier.WriteMessage(hctx, append([]byte{msgCoreAuth}, coreSignature...)); err != nil {
		return nil, Principal{}, err
	}
	d2c, c2d := sessionKeys(append(classical, quantum...), t.sum("crude link keys v1"))
	link = newLink(carrier, c2d, d2c)
	clear(d2c)
	clear(c2d)
	if mode == modeConnect {
		return link, principal, nil
	}
	if err := acceptPairing(ctx, link, host, PairRequest{Identity: payload.identity, Name: payload.name, SAS: deriveSAS(sasInput(hello, coreMsg, payloadBytes))}, &principal); err != nil {
		_ = carrier.Close()
		return nil, Principal{}, err
	}
	return link, principal, nil
}

// acceptPairing waits for both people. The device's answer and the owner's
// answer may come in either order; either "no" ends the attempt. A device that
// opened a pairing link answers at once, and then the owner can take minutes.
// The link is read all that time, so that it stays open and a device that
// leaves takes its question off the owner's screen.
func acceptPairing(ctx context.Context, link *Link, host Host, request PairRequest, principal *Principal) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type answer struct {
		ok  bool
		err error
	}
	device := make(chan answer, 1)
	go func() {
		kind, data, err := link.readRecord(ctx)
		if err == nil && (kind != innerPairConfirm || len(data) != 1) {
			err = errHandshake
		}
		device <- answer{err == nil && data[0] == 1, err}
	}()
	owner := make(chan answer, 1)
	go func() {
		ok, err := host.Pair(ctx, request)
		owner <- answer{ok, err}
	}()
	var deviceOK, ownerOK, haveDevice, haveOwner bool
	var early <-chan aheadRecord
	for !haveDevice || !haveOwner {
		select {
		case r := <-early:
			if r.err != nil {
				return r.err
			}
			return errHandshake // a device says nothing before it is admitted
		case a := <-device:
			if a.err != nil {
				return a.err
			}
			if !a.ok {
				return ErrPairingMismatch
			}
			deviceOK, haveDevice = true, true
			early = link.readAhead()
		case a := <-owner:
			if a.err != nil || !a.ok {
				// A typed refusal from the host, such as a closed window or
				// too many requests, reaches the device as it is; any other
				// answer reads as the owner's refusal.
				refused := &RefusedError{Code: CodePairingRefused, Message: "the core owner did not approve this device"}
				if typed, ok := errors.AsType[*RefusedError](a.err); ok {
					refused = typed
				}
				err := link.writeRecord(ctx, innerPairResult, append([]byte{pairResultRejected}, refusal(refused.Code, refused.Message)...))
				if err == nil && !haveDevice {
					// The confirmation may already be in flight. Closing a
					// socket with unread data can reset it on Windows and
					// discard the refusal. Drain the outstanding read only;
					// a late confirmation can never reverse this decision.
					select {
					case <-device:
					case <-ctx.Done():
					case <-time.After(time.Second):
					}
				}
				if a.err != nil {
					return a.err
				}
				return refused
			}
			ownerOK, haveOwner = true, true
		}
	}
	if !deviceOK || !ownerOK {
		return ErrPairingMismatch
	}
	id, err := host.Register(ctx, request.Identity, request.Name)
	if err == nil && id != request.Identity.DeviceID() {
		err = fmt.Errorf("remotelink: host registered device %q as %q", request.Identity.DeviceID(), id)
	}
	if err != nil {
		_ = link.writeRecord(ctx, innerPairResult, []byte{pairResultRejected})
		return err
	}
	if err := link.writeRecord(ctx, innerPairResult, append([]byte{pairResultAccepted}, id...)); err != nil {
		return err
	}
	principal.DeviceID, principal.Paired = id, true
	return nil
}
