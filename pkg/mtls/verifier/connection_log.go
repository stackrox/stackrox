package verifier

import (
	"crypto/tls"
	"crypto/x509"

	"github.com/stackrox/rox/generated/storage"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/pkg/mtls"
)

var log = logging.LoggerForModule()

// LogServerConnections wraps the final listener config to include the socket
// peer in its TLS connection logs. The address may belong to a proxy rather than
// the original client. Call it after configuring ALPN and callbacks.
func LogServerConnections(cfg *tls.Config) {
	wrapServerConfigForLogging(cfg, logServerConnection)
}

func wrapServerConfigForLogging(cfg *tls.Config, logConnection func(tls.ConnectionState, string)) {
	if cfg == nil {
		return
	}
	selectConfig := cfg.GetConfigForClient
	cfg.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		selected := cfg
		if selectConfig != nil {
			live, err := selectConfig(hello)
			if err != nil {
				return nil, err
			}
			if live != nil {
				selected = live
			}
		}
		var peerAddr string
		if hello != nil && hello.Conn != nil {
			if addr := hello.Conn.RemoteAddr(); addr != nil {
				peerAddr = addr.String()
			}
		}
		clientConfig := selected.Clone()
		clientConfig.VerifyConnection = wrapVerifyConnection(selected.VerifyConnection, peerAddr, logConnection)
		return clientConfig, nil
	}
}

func wrapVerifyConnection(existing func(tls.ConnectionState) error, peerAddr string, logConnection func(tls.ConnectionState, string)) func(tls.ConnectionState) error {
	return func(state tls.ConnectionState) error {
		if existing != nil {
			if err := existing(state); err != nil {
				return err
			}
		}
		logConnection(state, peerAddr)
		return nil
	}
}

// LogServerConnection logs negotiated TLS parameters without a socket address.
// Use it as a verifier when the server manages its own listener config.
func LogServerConnection(state tls.ConnectionState) error {
	logServerConnection(state, "")
	return nil
}

func logServerConnection(state tls.ConnectionState, peerAddr string) {
	fields := []interface{}{
		"tlsVersion", tls.VersionName(state.Version),
		"cipherSuite", tls.CipherSuiteName(state.CipherSuite),
		"group", namedGroupString(state.CurveID),
	}
	if peerAddr != "" {
		fields = append(fields, "peerAddr", peerAddr)
	}
	if len(state.VerifiedChains) != 0 {
		primary, _, _ := mtls.CACert()
		secondary, _, _ := mtls.SecondaryCACert()
		if service := verifiedPeerService(state.VerifiedChains, primary, secondary); service != "" {
			fields = append(fields, "peerService", service)
		}
	}
	log.Infow("Accepted TLS connection", fields...)
}

// A user CA can also be trusted for TLS, but it must not confer an ACS service identity.
func verifiedPeerService(chains [][]*x509.Certificate, serviceCAs ...*x509.Certificate) string {
	for _, chain := range chains {
		if len(chain) < 2 {
			continue
		}
		root := chain[len(chain)-1]
		for _, ca := range serviceCAs {
			if ca != nil && ca.Equal(root) {
				subject := mtls.SubjectFromCommonName(chain[0].Subject.CommonName)
				if subject.ServiceType != storage.ServiceType_UNKNOWN_SERVICE {
					return subject.CN()
				}
				break
			}
		}
	}
	return ""
}

func namedGroupString(group tls.CurveID) string {
	if group == 0 {
		return "RSA"
	}
	return group.String()
}
