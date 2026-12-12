package centralproxy

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/pkg/errors"
	"github.com/stackrox/rox/pkg/env"
	"github.com/stackrox/rox/pkg/mtls/certwatch"
	"github.com/stackrox/rox/pkg/mtls/verifier"
)

// proxyServerStartRetryInterval is the pause between proxy server start
// attempts while the serving certificate cannot be loaded yet. On OpenShift
// the service CA can create the sensor-proxy-tls Secret only after Sensor
// started — the volume mount is optional, so a pending certificate does not
// block core Sensor — and these retries then bring the proxy up without a
// Sensor restart once the certificate appears.
var proxyServerStartRetryInterval = 10 * time.Second

// StartProxyServerUntilReady starts the proxy server and keeps retrying while
// the serving certificate cannot be loaded, so a certificate that arrives
// after Sensor startup still brings the proxy up without a restart. It returns
// the running server, or nil when stop closed first. An unreadable certificate
// is the only error StartProxyServer reports, so retrying every error is
// exact.
func StartProxyServerUntilReady(h http.Handler, stop <-chan struct{}) *http.Server {
	for {
		server, err := StartProxyServer(h)
		if err == nil {
			return server
		}
		log.Errorf("Starting proxy server failed, retrying in %s: %v", proxyServerStartRetryInterval, err)
		select {
		case <-stop:
			log.Info("Proxy server start retries stopped with Sensor")
			return nil
		case <-time.After(proxyServerStartRetryInterval):
		}
	}
}

// StartProxyServer starts a dedicated HTTP server for the /proxy/central endpoint
// using the configured serving certificate. Returns the server instance for
// lifecycle management (e.g., graceful shutdown).
func StartProxyServer(h http.Handler) (*http.Server, error) {
	cert, err := tls.LoadX509KeyPair(env.CentralProxyCertPath.Setting(), env.CentralProxyKeyPath.Setting())
	if err != nil {
		return nil, errors.Wrap(err, "loading proxy TLS certificate")
	}

	tlsConfig, updateServerCert := proxyTLSConfig(cert)
	watchProxyServingCertificate(updateServerCert)
	proxyHandler, ok := h.(*Handler)
	if ok && proxyHandler.policy != nil {
		proxyHandler.policy.configureTLS(tlsConfig)
	}

	mux := http.NewServeMux()
	mux.Handle("/proxy/central/", http.StripPrefix("/proxy/central", h))

	server := &http.Server{
		Addr:              env.CentralProxyPort.Setting(),
		Handler:           mux,
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		log.Infof("Starting proxy server on %s", env.CentralProxyPort.Setting())
		if err := server.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
			log.Errorf("Proxy server failed: %v", err)
		}
	}()

	return server, nil
}

func watchProxyServingCertificate(updateServerCert func(*tls.Certificate)) {
	certwatch.WatchCertDir("sensor proxy", filepath.Dir(env.CentralProxyCertPath.Setting()),
		func(string) (*tls.Certificate, error) {
			cert, err := tls.LoadX509KeyPair(env.CentralProxyCertPath.Setting(), env.CentralProxyKeyPath.Setting())
			if err != nil {
				return nil, errors.Wrap(err, "loading rotated proxy certificate")
			}
			cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0])
			if err != nil {
				return nil, errors.Wrap(err, "parsing rotated proxy certificate")
			}
			return &cert, nil
		}, updateServerCert, certwatch.WithVerify(false))
}

func proxyTLSConfig(initialCert tls.Certificate) (*tls.Config, func(*tls.Certificate)) {
	var serverCert atomic.Pointer[tls.Certificate]
	serverCert.Store(&initialCert)
	config := verifier.DefaultTLSServerConfig(nil, []tls.Certificate{initialCert})
	// Disable resumption so every connection negotiates its client certificate.
	config.SessionTicketsDisabled = true
	config.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		live := config.Clone()
		live.GetConfigForClient = nil
		live.Certificates = []tls.Certificate{*serverCert.Load()}
		return live, nil
	}
	return config, func(cert *tls.Certificate) {
		if cert != nil {
			serverCert.Store(cert)
		}
	}
}
