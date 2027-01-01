package restserver

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"os"
)

// Fingerprint names a certificate, as "sha256:" and the hash of the whole certificate.
func Fingerprint(certificate *x509.Certificate) string {
	sum := sha256.Sum256(certificate.Raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// PinnedTLS trusts one certificate and nothing else: the server must show it as its own, and it must fit the address and the
// clock as any other. Without the first rule, a certificate that the pinned one signed would do too.
func PinnedTLS(certificate *x509.Certificate) *tls.Config {
	roots := x509.NewCertPool()
	roots.AddCert(certificate)
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, VerifyConnection: func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) == 0 || !state.PeerCertificates[0].Equal(certificate) {
			return &tls.CertificateVerificationError{UnverifiedCertificates: state.PeerCertificates, Err: errors.New("the server shows another certificate than the one it is known by")}
		}
		return nil
	}}
}

// LoadCertificate reads the first certificate of a PEM file.
func LoadCertificate(path string) (*x509.Certificate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("certificate file is unavailable")
	}
	for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
		if block.Type == "CERTIFICATE" {
			certificate, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil, errors.New("certificate file is invalid")
			}
			return certificate, nil
		}
	}
	return nil, errors.New("certificate file has no certificate")
}

// CertificateFingerprint is the fingerprint of the first certificate of a PEM file.
func CertificateFingerprint(path string) (string, error) {
	certificate, err := LoadCertificate(path)
	if err != nil {
		return "", err
	}
	return Fingerprint(certificate), nil
}
