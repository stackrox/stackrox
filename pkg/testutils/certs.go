package testutils

import (
	"crypto/fips140"
	"crypto/tls"
	"testing"

	"github.com/cloudflare/cfssl/csr"
	"github.com/cloudflare/cfssl/initca"
	"github.com/stretchr/testify/require"
)

// IssueSelfSignedCert issues a self-signed certificate.
func IssueSelfSignedCert(t *testing.T, commonName string, dnsNames ...string) tls.Certificate {
	req := csr.CertificateRequest{
		CN:         commonName,
		KeyRequest: csr.NewKeyRequest(),
		Hosts:      dnsNames,
		CA: &csr.CAConfig{
			// Must be 398 days or fewer to run on macOS. See https://support.apple.com/en-au/102028 for more information.
			Expiry: "8760h", // 365 days.
		},
	}

	// ALLOW-NOTE(fips140=only): cfssl's initca computes the Subject Key
	// Identifier with SHA-1 (RFC 5280 method 1). The SKI is an identifier,
	// not a security-sensitive digest.
	var caCert, caKey []byte
	var err error
	fips140.WithoutEnforcement(func() {
		caCert, _, caKey, err = initca.New(&req)
	})
	require.NoError(t, err)
	cert, err := tls.X509KeyPair(caCert, caKey)
	require.NoError(t, err)
	return cert
}
