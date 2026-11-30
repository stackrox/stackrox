package verifier

import (
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"net"
	"testing"

	"github.com/stackrox/rox/pkg/sync"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNamedGroupString(t *testing.T) {
	assert.Equal(t, "RSA", namedGroupString(0))
	assert.Equal(t, tls.CurveP256.String(), namedGroupString(tls.CurveP256))
	assert.Equal(t, tls.X25519MLKEM768.String(), namedGroupString(tls.X25519MLKEM768))
}

func TestVerifiedPeerService(t *testing.T) {
	t.Parallel()
	primary := &x509.Certificate{Raw: []byte("primary service CA")}
	secondary := &x509.Certificate{Raw: []byte("secondary service CA")}
	userCA := &x509.Certificate{Raw: []byte("user CA")}
	leaf := &x509.Certificate{Subject: pkix.Name{CommonName: "SENSOR_SERVICE: Sensor"}}
	unknown := &x509.Certificate{Subject: pkix.Name{CommonName: "not a service"}}

	for name, tc := range map[string]struct {
		chains [][]*x509.Certificate
		want   string
	}{
		"no verified chain":    {},
		"primary service CA":   {chains: [][]*x509.Certificate{{leaf, primary}}, want: "SENSOR_SERVICE: Sensor"},
		"secondary service CA": {chains: [][]*x509.Certificate{{leaf, secondary}}, want: "SENSOR_SERVICE: Sensor"},
		"user CA":              {chains: [][]*x509.Certificate{{leaf, userCA}}},
		"unknown service":      {chains: [][]*x509.Certificate{{unknown, primary}}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, verifiedPeerService(tc.chains, primary, secondary))
		})
	}
}

func TestLogServerConnections(t *testing.T) {
	t.Parallel()

	t.Run("does not log rejected connections", func(t *testing.T) {
		t.Parallel()
		cfg := &tls.Config{
			VerifyConnection: func(tls.ConnectionState) error {
				return errors.New("verify failed")
			},
		}
		wrapServerConfigForLogging(cfg, func(tls.ConnectionState, string) {
			t.Error("logged a rejected connection")
		})
		selected, err := cfg.GetConfigForClient(&tls.ClientHelloInfo{})
		require.NoError(t, err)
		assert.EqualError(t, selected.VerifyConnection(tls.ConnectionState{}), "verify failed")
	})

	t.Run("uses the selected config and captures each peer independently", func(t *testing.T) {
		t.Parallel()
		live := &tls.Config{
			ClientAuth: tls.RequireAndVerifyClientCert,
			NextProtos: []string{"h2"},
		}
		cfg := &tls.Config{
			GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
				return live, nil
			},
		}
		logged := make(chan string, 2)
		wrapServerConfigForLogging(cfg, func(_ tls.ConnectionState, peerAddr string) {
			logged <- peerAddr
		})

		peers := []string{"192.0.2.1:1234", "[2001:db8::1]:5678"}
		var wg sync.WaitGroup
		for _, peer := range peers {
			wg.Go(func() {
				selected, err := cfg.GetConfigForClient(&tls.ClientHelloInfo{Conn: connWithPeerAddr{peerAddr: peer}})
				if !assert.NoError(t, err) || !assert.NotNil(t, selected) {
					return
				}
				assert.NotSame(t, live, selected)
				assert.Equal(t, live.ClientAuth, selected.ClientAuth)
				assert.Equal(t, live.NextProtos, selected.NextProtos)
				assert.NoError(t, selected.VerifyConnection(tls.ConnectionState{}))
			})
		}
		wg.Wait()
		close(logged)
		var got []string
		for peer := range logged {
			got = append(got, peer)
		}
		assert.ElementsMatch(t, peers, got)
		assert.Nil(t, live.VerifyConnection, "the shared live config was modified")
	})

	t.Run("propagates config selection failure", func(t *testing.T) {
		t.Parallel()
		cfg := &tls.Config{
			GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
				return nil, errors.New("selection failed")
			},
		}
		LogServerConnections(cfg)
		selected, err := cfg.GetConfigForClient(&tls.ClientHelloInfo{})
		assert.EqualError(t, err, "selection failed")
		assert.Nil(t, selected)
	})

	t.Run("no-op on nil config", func(t *testing.T) {
		t.Parallel()
		assert.NotPanics(t, func() {
			LogServerConnections(nil)
		})
	})
}

type connWithPeerAddr struct {
	net.Conn
	peerAddr string
}

func (c connWithPeerAddr) RemoteAddr() net.Addr {
	addr, _ := net.ResolveTCPAddr("tcp", c.peerAddr)
	return addr
}
