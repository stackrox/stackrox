package centralproxy

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// writeServingCertificate writes a serving certificate pair at the given
// paths, standing in for the service CA provisioning the sensor-proxy-tls
// Secret after Sensor started.
func writeServingCertificate(t *testing.T, cert tls.Certificate, certPath, keyPath string) {
	t.Helper()
	keyDER, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0o644))
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600))
}

// shortenProxyServerRetryPacing shortens the proxy server start retry interval
// for the test and restores it afterwards.
func shortenProxyServerRetryPacing(t *testing.T) {
	t.Helper()
	oldInterval := proxyServerStartRetryInterval
	proxyServerStartRetryInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		proxyServerStartRetryInterval = oldInterval
	})
}

func TestStartProxyServerUntilReadyStartsWhenCertificateArrives(t *testing.T) {
	shortenProxyServerRetryPacing(t)

	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	t.Setenv("ROX_CENTRAL_PROXY_CERT_PATH", certPath)
	t.Setenv("ROX_CENTRAL_PROXY_KEY_PATH", keyPath)
	t.Setenv("ROX_CENTRAL_PROXY_PORT", "127.0.0.1:0")

	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	serverc := make(chan *http.Server, 1)
	go func() {
		serverc <- StartProxyServerUntilReady(http.NewServeMux(), stop)
	}()

	// Without a certificate the retry loop must not produce a server.
	select {
	case server := <-serverc:
		t.Fatalf("proxy server started without a serving certificate: %v", server)
	default:
	}

	ca, caKey := testProxyCA(t)
	writeServingCertificate(t, signedTestCertificate(t, ca, caKey, "sensor-proxy",
		x509.ExtKeyUsageServerAuth), certPath, keyPath)

	select {
	case server := <-serverc:
		require.NotNil(t, server, "the proxy server must start once the certificate exists")
		require.NoError(t, server.Close())
	case <-time.After(5 * time.Second):
		t.Fatal("the proxy server did not start after the certificate appeared")
	}
}

func TestStartProxyServerUntilReadyStopsWithSensor(t *testing.T) {
	shortenProxyServerRetryPacing(t)

	dir := t.TempDir()
	t.Setenv("ROX_CENTRAL_PROXY_CERT_PATH", filepath.Join(dir, "tls.crt"))
	t.Setenv("ROX_CENTRAL_PROXY_KEY_PATH", filepath.Join(dir, "tls.key"))
	t.Setenv("ROX_CENTRAL_PROXY_PORT", "127.0.0.1:0")

	// A stop channel that is already closed stands for Sensor shutting down
	// before the serving certificate ever appears.
	stop := make(chan struct{})
	close(stop)

	done := make(chan *http.Server, 1)
	go func() {
		done <- StartProxyServerUntilReady(http.NewServeMux(), stop)
	}()
	select {
	case server := <-done:
		require.Nil(t, server, "the retry loop must yield no server when stopped")
	case <-time.After(2 * time.Second):
		t.Fatal("the retry loop kept running after stop closed")
	}
}
