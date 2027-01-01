package restserver

import (
	"crypto/sha256"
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
