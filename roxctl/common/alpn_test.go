package common

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/stackrox/rox/pkg/clientconn"
	"github.com/stackrox/rox/pkg/grpc/alpn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	downgrade "golang.stackrox.io/grpc-http1/server"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

type alpnCase struct {
	protocols []string
	selected  string
	httpMajor int
	direct    bool
}

func TestGRPCALPN(t *testing.T) {
	for name, tc := range map[string]alpnCase{
		"proxy HTTP/2":   {[]string{"h2", "http/1.1"}, "h2", 2, false},
		"proxy HTTP/1.1": {[]string{"http/1.1"}, "http/1.1", 1, false},
		"direct gRPC":    {[]string{"h2"}, "h2", 2, true},
	} {
		t.Run(name, func(t *testing.T) {
			testGRPCALPN(t, tc)
		})
	}
}

func TestGRPCALPNProxyWithoutALPN(t *testing.T) {
	// grpc-go reads its ALPN enforcement setting at process startup.
	if os.Getenv("GRPC_ENFORCE_ALPN_ENABLED") == "false" {
		testGRPCALPN(t, alpnCase{httpMajor: 1})
		return
	}

	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), "GRPC_ENFORCE_ALPN_ENABLED=false")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

func testGRPCALPN(t *testing.T, tc alpnCase) {
	t.Helper()
	g := grpc.NewServer()
	healthpb.RegisterHealthServer(g, health.NewServer())
	defer g.Stop()
	var handler http.Handler = g
	if !tc.direct {
		handler = downgrade.CreateDowngradingHandler(g, http.NotFoundHandler())
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, tc.selected, r.TLS.NegotiatedProtocol)
		assert.Equal(t, tc.httpMajor, r.ProtoMajor)
		handler.ServeHTTP(w, r)
	}))
	srv.EnableHTTP2 = tc.httpMajor == 2
	srv.TLS = &tls.Config{GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		assert.Contains(t, hello.SupportedProtos, "h2")
		if tc.direct {
			assert.Contains(t, hello.SupportedProtos, alpn.PureGRPCALPNString)
		} else {
			assert.Contains(t, hello.SupportedProtos, "http/1.1")
			assert.NotContains(t, hello.SupportedProtos, alpn.PureGRPCALPNString)
		}
		conf := srv.TLS.Clone()
		conf.NextProtos = tc.protocols
		return conf, nil
	}}
	srv.StartTLS()
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	conn, err := createGRPCConn(grpcConfig{endpoint: srv.Listener.Addr().String(), useDirectGRPC: tc.direct, opts: clientconn.Options{TLS: clientconn.TLSConfigOptions{RootCAs: roots, ServerName: srv.Certificate().DNSNames[0]}}})
	require.NoError(t, err)
	defer func() { assert.NoError(t, conn.Close()) }()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	resp, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	require.NoError(t, err)
	assert.Equal(t, healthpb.HealthCheckResponse_SERVING, resp.GetStatus())
}
