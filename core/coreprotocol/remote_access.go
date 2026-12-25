package coreprotocol

import (
	"time"

	"crude/internal/network"
)

// Remote access commands. Every command requires an authenticated local host
// session: a paired device can never list, approve or revoke devices.
const (
	RemoteCertificatesRead = "remote.certificates.read"
	RemoteAccessRead       = "remote.access.read"
	RemoteAccessWatch      = "remote.access.watch"
	RemotePairingShow      = "remote.pairing.show"
	RemotePairingHide      = "remote.pairing.hide"
	RemotePairingOpen      = "remote.pairing.open"
	RemotePairingClose     = "remote.pairing.close"
	RemotePairingDecide    = "remote.pairing.decide"
	RemoteDeviceRevoke     = "remote.device.revoke"
)

// RemoteAccessConfig is an application-only value owned and persisted by the
// existing settings owner. The service does not create a second config file.
type RemoteAccessConfig struct {
	Enabled bool `json:"enabled"`
	// ListenAddress selects one or more host interfaces on a shared TCP port.
	ListenAddress string `json:"listen_address"`
	// PublicURL is the address that people open, for example a Tailscale or
	// reverse-proxy URL. Empty means direct access.
	PublicURL string `json:"public_url"`
	// CertificateID or the certificate and key files override automatic HTTPS on direct LAN binds.
	CertificateID   string        `json:"certificate_id"`
	CertificateFile string        `json:"certificate_file"`
	KeyFile         string        `json:"key_file"`
	GracePeriod     time.Duration `json:"grace_period"` // zero inherits 15 minutes
}

// RemoteCertificate is public metadata only. ID is the SHA-256 leaf digest.
type RemoteCertificate struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Store     string    `json:"store"`
	Issuer    string    `json:"issuer"`
	Names     []string  `json:"names"`
	Algorithm string    `json:"algorithm"`
	ValidFrom time.Time `json:"valid_from"`
	Expires   time.Time `json:"expires"`
	Problem   string    `json:"problem"`
}

// RemoteCertificates contains the local system identities available for HTTPS.
type RemoteCertificates struct {
	Items  []RemoteCertificate `json:"items"`
	Notice string              `json:"notice"`
}

// RemoteDevice is one paired device. Fingerprint identifies its public key.
type RemoteDevice struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Fingerprint string    `json:"fingerprint"`
	CreatedAt   time.Time `json:"created_at"`
	LastSeen    time.Time `json:"last_seen"`
	RevokedAt   time.Time `json:"revoked_at"`
}

// RemotePairingRequest is a device that waits for the owner's decision. The
// owner approves it only when Emoji match the device's screen exactly.
type RemotePairingRequest struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Fingerprint string    `json:"fingerprint"`
	Emoji       []string  `json:"emoji"`
	EmojiNames  []string  `json:"emoji_names"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// RemotePairing is the owner's pairing window.
type RemotePairing struct {
	Open      bool                   `json:"open"`
	ExpiresAt time.Time              `json:"expires_at"`
	Requests  []RemotePairingRequest `json:"requests"`
}

// RemoteAccessView never includes private keys.
type RemoteAccessView struct {
	// Revision changes with every change to this view.
	Revision uint64             `json:"revision"`
	Config   RemoteAccessConfig `json:"config"`
	// URL is the address to open on a device, with the core fingerprint in
	// its fragment. It is empty while the service is not listening.
	URL string `json:"url"`
	// AdditionalURLs lists the other direct addresses, without pairing fragments.
	AdditionalURLs []string `json:"additional_urls"`
	// CertificateSHA256 is the browser-verifiable digest of a local self-signed leaf.
	CertificateSHA256 string `json:"certificate_sha256"`
	// Fingerprint identifies the core's public link identity.
	Fingerprint string         `json:"fingerprint"`
	Pairing     RemotePairing  `json:"pairing"`
	Devices     []RemoteDevice `json:"devices"`
	// Interfaces lists active adapters on the host, in pairing preference order.
	Interfaces []network.RemoteInterface `json:"interfaces"`
	// ListenError is the reason the service is not listening, if any.
	ListenError string `json:"listen_error"`
}

// RemotePairingDecision is the owner's answer to one pairing request.
type RemotePairingDecision struct {
	RequestID string `json:"request_id"`
	Accept    bool   `json:"accept"`
}

// RemoteRevokeRequest names the paired device to remove.
type RemoteRevokeRequest struct {
	DeviceID string `json:"device_id"`
}

// RemoteAccessWatchRequest waits until the view's revision differs from
// Revision, so that a pairing screen shows a new request without delay.
type RemoteAccessWatchRequest struct {
	Revision uint64 `json:"revision"`
}
