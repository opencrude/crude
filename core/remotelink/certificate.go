package remotelink

import (
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"time"
)

// A noncritical extension lets ordinary browsers use the RSA certificate.
// Only the native client interprets the binding, and only with a known pin.
var bindingOID = asn1.ObjectIdentifier{2, 25, 1823542031, 1}

func bindingMessage(spki []byte, expires time.Time) []byte {
	sum := sha256.Sum256(spki)
	msg := append([]byte("crude local HTTPS key v1\x00"), sum[:]...)
	return binary.BigEndian.AppendUint64(msg, uint64(expires.Unix()))
}

// BindCertificate authorizes a separate HTTPS key until the leaf expires.
// The TLS key alone cannot extend this authorization by reissuing the leaf.
func (id *Identity) BindCertificate(key any, expires time.Time) (pkix.Extension, error) {
	spki, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		return pkix.Extension{}, err
	}
	sig, err := id.sign(bindingMessage(spki, expires))
	if err != nil {
		return pkix.Extension{}, err
	}
	value, err := asn1.Marshal(append(id.Public().Bytes(), sig...))
	return pkix.Extension{Id: bindingOID, Value: value}, err
}

// BoundCertificate checks the host signature against an independently supplied
// pin. Callers must still check the certificate's name, validity and TLS usage.
func BoundCertificate(cert *x509.Certificate, pin string) bool {
	if pin == "" || cert.IsCA || cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil {
		return false
	}
	for _, ext := range cert.Extensions {
		if !ext.Id.Equal(bindingOID) {
			continue
		}
		var proof []byte
		rest, err := asn1.Unmarshal(ext.Value, &proof)
		if err != nil || len(rest) != 0 || len(proof) != publicSize+signatureSize {
			return false
		}
		host, err := ParsePublicIdentity(proof[:publicSize])
		return err == nil && host.Fingerprint() == pin && host.verify(bindingMessage(cert.RawSubjectPublicKeyInfo, cert.NotAfter), proof[publicSize:]) == nil
	}
	return false
}
