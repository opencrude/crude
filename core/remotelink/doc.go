// Package remotelink is the end-to-end secure channel between a paired device
// and a Crude core. It runs inside any message carrier (a WebSocket behind
// HTTPS, Tailscale or a reverse proxy) and trusts none of them: a proxy that
// terminates TLS still sees only ciphertext.
//
// Each link runs a hybrid post-quantum handshake (X25519 and ML-KEM-768 for
// the session secret, Ed25519 and ML-DSA-65 for both identities), then carries
// ChaCha20-Poly1305 records whose keys ratchet forward. A device that the core
// does not know can join only while the core owner holds a pairing window
// open, and only after both people compare the same short emoji string.
package remotelink
