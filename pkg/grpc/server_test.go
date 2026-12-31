package grpc

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/pkg/errors"
	v1 "github.com/stackrox/rox/generated/api/v1"
	"github.com/stackrox/rox/generated/internalapi/sensor"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/errox"
	"github.com/stackrox/rox/pkg/grpc/alpn"
	"github.com/stackrox/rox/pkg/grpc/authz/allow"
	"github.com/stackrox/rox/pkg/grpc/routes"
	"github.com/stackrox/rox/pkg/mtls/verifier"
	"github.com/stackrox/rox/pkg/testutils"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

type APIServerSuite struct {
	suite.Suite
}

func (a *APIServerSuite) SetupTest() {
	// In order to start the gRPC server, we need to have the MTLS environment variables
	// pointing to some valid certificate/key pair. In this case we are using the ones
	// created for local-sensor, which are dummy self-signed certificates.
	a.T().Setenv("ROX_MTLS_CERT_FILE", "../../tools/local-sensor/certs/cert.pem")
	a.T().Setenv("ROX_MTLS_KEY_FILE", "../../tools/local-sensor/certs/key.pem")
	a.T().Setenv("ROX_MTLS_CA_FILE", "../../tools/local-sensor/certs/caCert.pem")
	a.T().Setenv("ROX_MTLS_CA_KEY_FILE", "../../tools/local-sensor/certs/caKey.pem")

	setUpPrintSocketInfoFunction(a.T())
}

func Test_APIServerSuite(t *testing.T) {
	suite.Run(t, new(APIServerSuite))
}

var _ suite.SetupTestSuite = &APIServerSuite{}

func (a *APIServerSuite) TestEnvValues() {
	cases := map[string]int{
		"":         defaultMaxResponseMsgSize,
		"notAnInt": defaultMaxResponseMsgSize,
		"1337":     1337,
	}

	for envValue, expected := range cases {
		a.Run(fmt.Sprintf("%s=%d", envValue, expected), func() {
			a.T().Setenv(maxResponseMsgSizeSetting.EnvVar(), envValue)
			a.Assert().Equal(expected, maxResponseMsgSize())
		})
	}
}

func waitForPortToBeFree(t *testing.T, port uint64) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()

	for {
		select {
		case <-ticker.C:
			listener, err := net.Listen("tcp4", fmt.Sprintf(":%d", port))
			if err != nil {
				t.Logf("Port %d still in use on tcp4", port)
				continue
			}
			if errClose := listener.Close(); errClose != nil {
				t.Logf("Closing tcp4 listener on port %d failed: %v", port, errClose)
			}

			listener, err = net.Listen("tcp6", fmt.Sprintf(":%d", port))
			if err != nil {
				t.Logf("Port %d still in use on tcp6", port)
				continue
			}
			if errClose := listener.Close(); errClose != nil {
				t.Logf("Closing tcp6 listener on port %d failed: %v", port, errClose)
			}

			return

		case <-timer.C:
			t.Logf("Timed out waiting for free port on: %d", port)
		}
	}
}

func (a *APIServerSuite) Test_TwoTestsStartingAPIs() {
	testPort := testutils.GetFreeTestPort()
	api1 := newAPIForTest(a.T(), defaultConf(testPort))
	api2 := newAPIForTest(a.T(), defaultConf(testPort))

	for i, api := range []API{api1, api2} {
		// Running two tests that start the API results in failure.
		a.Run(fmt.Sprintf("API test %d", i), func() {
			waitForPortToBeFree(a.T(), testPort)
			a.Assert().NoError(api.Start().Wait())
			a.Require().True(api.Stop())
		})
	}
}

func (a *APIServerSuite) Test_CustomAPI() {
	http.DefaultTransport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true}

	a.Run("fetch data from /test", func() {
		testPort := testutils.GetFreeTestPort()
		cfg, endpointReached := configWithCustomRoute(testPort)
		api := newAPIForTest(a.T(), cfg)
		a.T().Cleanup(func() { api.Stop() })
		a.Assert().NoError(api.Start().Wait())

		a.requestWithoutErr(fmt.Sprintf("https://localhost:%d/test", testPort))
		a.waitForSignal(endpointReached)
	})

	a.Run("cannot fetch data from /test after server stopped", func() {
		testPort := testutils.GetFreeTestPort()
		cfg, endpointReached := configWithCustomRoute(testPort)
		api := newAPIForTest(a.T(), cfg)
		a.Assert().NoError(api.Start().Wait())
		a.Require().True(api.Stop())

		resp, err := http.Get(fmt.Sprintf("https://localhost:%d/test", testPort))
		defer testutils.SafeClientClose(resp)
		a.Require().Error(err)
		a.Require().False(endpointReached.IsDone())
	})
}

func (a *APIServerSuite) Test_Stop_CalledMultipleTimes() {
	api := newAPIForTest(a.T(), defaultConf(testutils.GetFreeTestPort()))

	a.Assert().NoError(api.Start().Wait())

	a.Require().True(api.Stop())
	// second call should return false as stop already finished
	a.Require().False(api.Stop())
}

type shutdownStreamService struct {
	sensor.UnimplementedComplianceServiceServer
}

func (s *shutdownStreamService) RegisterServiceServer(server *grpc.Server) {
	sensor.RegisterComplianceServiceServer(server, s)
}

func (*shutdownStreamService) RegisterServiceHandler(context.Context, *runtime.ServeMux, *grpc.ClientConn) error {
	return nil
}

func (*shutdownStreamService) AuthFuncOverride(ctx context.Context, _ string) (context.Context, error) {
	p, _ := peer.FromContext(ctx)
	if p == nil {
		return ctx, errors.New("missing peer")
	}
	if _, ok := p.AuthInfo.(credentials.TLSInfo); !ok {
		return ctx, errors.New("missing TLS peer information")
	}
	return ctx, nil
}

func (*shutdownStreamService) Communicate(stream sensor.ComplianceService_CommunicateServer) error {
	if err := stream.SendHeader(metadata.MD{}); err != nil {
		return err
	}
	_, err := stream.Recv()
	return err
}

func (a *APIServerSuite) Test_ShutdownActiveStream() {
	for name, finishStream := range map[string]bool{
		"client finishes during drain": true,
		"client stays connected":       false,
	} {
		a.Run(name, func() {
			port := testutils.GetFreeTestPort()
			addr := fmt.Sprintf("localhost:%d", port)
			api := newAPIForTest(a.T(), defaultConf(port))
			api.Register(&shutdownStreamService{})
			a.Require().NoError(api.Start().Wait())
			a.T().Cleanup(func() { api.Stop() })

			creds := credentials.NewTLS(&tls.Config{
				InsecureSkipVerify: true,
				NextProtos:         []string{alpn.PureGRPCALPNString},
			})
			conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(creds))
			a.Require().NoError(err)
			a.T().Cleanup(func() { a.Require().NoError(conn.Close()) })
			ctx, cancel := context.WithTimeout(a.T().Context(), 10*time.Second)
			defer cancel()
			stream, err := sensor.NewComplianceServiceClient(conn).Communicate(ctx)
			a.Require().NoError(err)
			_, err = stream.Header()
			a.Require().NoError(err)

			timeout := 100 * time.Millisecond
			if finishStream {
				timeout = 5 * time.Second
			}
			drainCtx, cancelDrain := context.WithTimeout(ctx, timeout)
			defer cancelDrain()
			done := make(chan bool, 1)
			go func() { done <- api.Shutdown(drainCtx) }()
			if finishStream {
				// Wait for shutdown to close the listener before finishing the RPC.
				a.Require().Eventually(func() bool {
					probe, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
					if err != nil {
						return errors.Is(err, syscall.ECONNREFUSED)
					}
					_ = probe.Close()
					return false
				}, 3*time.Second, 10*time.Millisecond)
				a.Require().False(api.Stop())
				a.Require().NoError(stream.Send(&sensor.MsgFromCompliance{}))
			}
			_, err = stream.Recv()
			if finishStream {
				a.Require().ErrorIs(err, io.EOF)
			} else {
				a.Require().Equal(codes.Unavailable, status.Code(err))
				a.Require().ErrorIs(drainCtx.Err(), context.DeadlineExceeded)
			}
			select {
			case started := <-done:
				a.Require().True(started)
			case <-ctx.Done():
				a.FailNow("Shutdown did not return")
			}
			if finishStream {
				a.Require().NoError(drainCtx.Err())
			}
		})
	}
}

func (a *APIServerSuite) Test_ShutdownActiveHTTP() {
	port := testutils.GetFreeTestPort()
	cfg, reached := configWithCustomRoute(port)
	cfg.CustomRoutes[0].ServerHandler = http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		reached.Signal()
		<-r.Context().Done()
	})
	api := newAPIForTest(a.T(), cfg)
	a.Require().NoError(api.Start().Wait())
	a.T().Cleanup(func() { api.Stop() })
	client := &http.Client{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		Timeout:   10 * time.Second,
	}
	defer client.CloseIdleConnections()
	done := make(chan error, 1)
	go func() {
		resp, err := client.Get(fmt.Sprintf("https://localhost:%d/test", port))
		testutils.SafeClientClose(resp)
		done <- err
	}()
	a.waitForSignal(reached)

	ctx, cancel := context.WithTimeout(a.T().Context(), 100*time.Millisecond)
	defer cancel()
	a.Require().True(api.Shutdown(ctx))
	a.Require().ErrorIs(ctx.Err(), context.DeadlineExceeded)
	err := <-done
	a.Require().Error(err)
	a.Require().NotErrorIs(err, context.DeadlineExceeded, "the server should close the connection before the client times out")
}

// Hold transport initialization until the server closes the in-process connection.
type pendingHandshakeCreds struct {
	credsFromConn
	started concurrency.Signal
}

func (c *pendingHandshakeCreds) ServerHandshake(conn net.Conn) (net.Conn, credentials.AuthInfo, error) {
	c.started.Signal()
	_, err := io.Copy(io.Discard, conn)
	if err == nil {
		err = io.EOF
	}
	return nil, nil, err
}

func TestShutdownPendingHandshake(t *testing.T) {
	api := NewAPI(Config{}).(*apiImpl)
	creds := &pendingHandshakeCreds{started: concurrency.NewSignal()}
	api.grpcServer = grpc.NewServer(grpc.Creds(creds))
	dial := api.listenOnLocalEndpoint(api.grpcServer)
	client, err := dial(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	require.True(t, concurrency.WaitWithTimeout(&creds.started, 3*time.Second))

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	stopped := concurrency.NewSignal()
	go func() {
		api.Shutdown(ctx)
		stopped.Signal()
	}()
	require.True(t, concurrency.WaitWithTimeout(&stopped, 3*time.Second))
	require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
}

type blockedStreamService struct {
	sensor.UnimplementedComplianceServiceServer
	onCanceled func()
	release    concurrency.Signal
}

func (s *blockedStreamService) Communicate(stream sensor.ComplianceService_CommunicateServer) error {
	if err := stream.SendHeader(metadata.MD{}); err != nil {
		return err
	}
	if _, err := stream.Recv(); err != nil {
		if status.Code(err) == codes.Canceled {
			s.onCanceled()
		}
		return err
	}
	if err := stream.Send(&sensor.MsgToCompliance{}); err != nil {
		return err
	}
	s.release.Wait()
	return nil
}

func TestShutdownWithOccupiedHandlerSlot(t *testing.T) {
	api := NewAPI(Config{}).(*apiImpl)
	// Make Stop wait deterministically while the handler owns the only slot.
	api.grpcServer = grpc.NewServer(grpc.MaxConcurrentStreams(1), grpc.WaitForHandlers(true))
	canceled := concurrency.NewSignal()
	svc := &blockedStreamService{onCanceled: func() { canceled.Signal() }, release: concurrency.NewSignal()}
	defer svc.release.Signal()
	sensor.RegisterComplianceServiceServer(api.grpcServer, svc)
	dial := api.listenOnLocalEndpoint(api.grpcServer)
	var dials atomic.Int32
	conn, err := api.connectToLocalEndpoint(func(ctx context.Context) (net.Conn, error) {
		dials.Add(1)
		return dial(ctx)
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := sensor.NewComplianceServiceClient(conn)
	firstCtx, cancelFirst := context.WithCancel(ctx)
	defer cancelFirst()
	first, err := client.Communicate(firstCtx)
	require.NoError(t, err)
	_, err = first.Header()
	require.NoError(t, err)
	cancelFirst()
	require.True(t, concurrency.WaitWithTimeout(&canceled, time.Second), "server did not observe stream cancellation")

	replacement, err := client.Communicate(ctx)
	require.NoError(t, err)
	require.NoError(t, replacement.Send(&sensor.MsgFromCompliance{}))
	_, err = replacement.Recv()
	require.NoError(t, err, "replacement handler did not acquire the slot")
	require.EqualValues(t, 1, dials.Load(), "replacement should reuse the original transport")

	drainCtx, cancelDrain := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancelDrain()
	stopped := concurrency.NewSignal()
	go func() {
		api.Shutdown(drainCtx)
		stopped.Signal()
	}()
	require.True(t, concurrency.WaitWithTimeout(&stopped, 3*time.Second))
	require.ErrorIs(t, drainCtx.Err(), context.DeadlineExceeded)
	_, err = replacement.Recv()
	require.Equal(t, codes.Unavailable, status.Code(err))
}

// A read deadline lets the test park the server's transport reader until the
// canceled handler releases its slot.
type parkedReaderConn struct {
	net.Conn
	parked  concurrency.Signal
	release *concurrency.Signal
}

func (c *parkedReaderConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		c.parked.Signal()
		c.release.Wait()
	}
	return n, err
}

type parkedReaderCreds struct {
	credsFromConn
	accepted chan *parkedReaderConn
	release  *concurrency.Signal
}

func (c *parkedReaderCreds) ServerHandshake(conn net.Conn) (net.Conn, credentials.AuthInfo, error) {
	reader := &parkedReaderConn{Conn: conn, parked: concurrency.NewSignal(), release: c.release}
	c.accepted <- reader
	return reader, nil, nil
}

func TestShutdownWhileReaderWaitsForCanceledHandler(t *testing.T) {
	release := concurrency.NewSignal()
	defer release.Signal()
	handlerDone := concurrency.NewSignal()
	canceled := concurrency.NewSignal()
	svc := &blockedStreamService{onCanceled: func() {
		canceled.Signal()
		release.Wait()
		handlerDone.Signal()
	}}
	creds := &parkedReaderCreds{accepted: make(chan *parkedReaderConn, 1), release: &handlerDone}
	api := NewAPI(Config{}).(*apiImpl)
	api.grpcServer = grpc.NewServer(grpc.Creds(creds), grpc.MaxConcurrentStreams(1))
	sensor.RegisterComplianceServiceServer(api.grpcServer, svc)
	t.Cleanup(func() { api.Stop() })
	conn, err := api.connectToLocalEndpoint(api.listenOnLocalEndpoint(api.grpcServer))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	stream, err := sensor.NewComplianceServiceClient(conn).Communicate(streamCtx)
	require.NoError(t, err)
	_, err = stream.Header()
	require.NoError(t, err)
	reader := <-creds.accepted
	cancelStream()
	require.True(t, concurrency.WaitWithTimeout(&canceled, time.Second))
	require.NoError(t, reader.SetReadDeadline(time.Now()))
	require.True(t, concurrency.WaitWithTimeout(&reader.parked, time.Second))
	// net.Pipe rejects deadline changes once either end is closed.
	require.NoError(t, reader.SetWriteDeadline(time.Time{}))

	drainCtx, cancelDrain := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancelDrain()
	stopped := concurrency.NewSignal()
	go func() {
		api.Shutdown(drainCtx)
		stopped.Signal()
	}()
	require.True(t, concurrency.WaitWithTimeout(&stopped, 3*time.Second), "shutdown waited for the canceled handler")
	require.ErrorIs(t, drainCtx.Err(), context.DeadlineExceeded)
	require.ErrorIs(t, reader.SetWriteDeadline(time.Time{}), io.ErrClosedPipe)
	require.False(t, handlerDone.IsDone())
}

func (a *APIServerSuite) Test_CantCallStartMultipleTimes() {
	api := newAPIForTest(a.T(), defaultConf(testutils.GetFreeTestPort()))
	a.Assert().NoError(api.Start().Wait())
	a.Require().True(api.Stop())
	a.Assert().Error(api.Start().Wait())
}

func (a *APIServerSuite) requestWithoutErr(url string) {
	resp, err := http.Get(url)
	defer testutils.SafeClientClose(resp)
	a.Require().NoError(err)
}

func (a *APIServerSuite) waitForSignal(s *concurrency.Signal) {
	select {
	case <-s.Done():
		break
	case <-time.After(2 * time.Second):
		a.FailNow("Should have received request on endpoint")
	}
}

func configWithCustomRoute(port uint64) (Config, *concurrency.Signal) {
	endpointReached := concurrency.NewSignal()
	cfg := defaultConf(port)
	handler := &testHandler{received: &endpointReached}
	cfg.CustomRoutes = []routes.CustomRoute{
		{
			Route:         "/test",
			Authorizer:    allow.Anonymous(),
			ServerHandler: handler,
		},
	}
	return cfg, &endpointReached
}

func defaultConf(port uint64) Config {
	return Config{
		Endpoints: []*EndpointConfig{
			{
				ListenEndpoint: fmt.Sprintf(":%d", port),
				TLS:            verifier.NonCA{},
				ServeGRPC:      true,
				ServeHTTP:      true,
			},
		},
	}
}

type testHandler struct {
	received *concurrency.Signal
}

func (h *testHandler) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	h.received.Signal()
	_, _ = w.Write([]byte("Hello!"))
}

// Testing server error response from gRPC Gateway.
type pingServiceTestErrorImpl struct {
	v1.UnimplementedPingServiceServer
}

func (s *pingServiceTestErrorImpl) RegisterServiceServer(grpcServer *grpc.Server) {
	v1.RegisterPingServiceServer(grpcServer, s)
}

func (s *pingServiceTestErrorImpl) RegisterServiceHandler(ctx context.Context, mux *runtime.ServeMux, conn *grpc.ClientConn) error {
	return v1.RegisterPingServiceHandler(ctx, mux, conn)
}

func (s *pingServiceTestErrorImpl) AuthFuncOverride(ctx context.Context, fullMethodName string) (context.Context, error) {
	return ctx, allow.Anonymous().Authorized(ctx, fullMethodName)
}

func (s *pingServiceTestErrorImpl) Ping(context.Context, *v1.Empty) (*v1.PongMessage, error) {
	return nil, errors.Wrap(errox.InvalidArgs, "missing argument")
}

func (a *APIServerSuite) Test_GRPC_Server_Error_Response() {
	testPort := testutils.GetFreeTestPort()
	url := fmt.Sprintf("https://localhost:%d/v1/ping", testPort)
	jsonPayload := `{"code":3, "details":[], "error":"missing argument: invalid arguments", "message":"missing argument: invalid arguments"}`

	http.DefaultTransport.(*http.Transport).TLSClientConfig = &tls.Config{InsecureSkipVerify: true}

	api := newAPIForTest(a.T(), defaultConf(testPort))
	grpcServiceHandler := &pingServiceTestErrorImpl{}
	api.Register(grpcServiceHandler)
	a.Assert().NoError(api.Start().Wait())
	a.T().Cleanup(func() { api.Stop() })

	resp, err := http.Get(url)
	defer testutils.SafeClientClose(resp)
	a.Require().NoError(err)

	body, err := io.ReadAll(resp.Body)
	a.Require().NoError(err)

	bodyStr := string(body)
	a.Assert().JSONEq(jsonPayload, bodyStr)
}

func newAPIForTest(t *testing.T, config Config) API {
	api := NewAPI(config)
	impl, ok := api.(*apiImpl)
	require.True(t, ok)
	impl.debugLog = newDebugLogger(t)
	return api
}

func setUpPrintSocketInfoFunction(t *testing.T) {
	printSocketInfo = func(_ *testing.T) {
		if r := recover(); r != nil {
			if err, ok := r.(string); ok {
				if strings.Contains(err, syscall.EADDRINUSE.Error()) {
					t.Log("-----------------------------------------------")
					t.Log(" STACK TRACE INFO")
					t.Log("-----------------------------------------------")
					if printErr := testPrintStackTraceInfo(t); printErr != nil {
						t.Log(printErr)
					}
					t.Log("-----------------------------------------------")
					t.Log(" SOCKET INFO")
					t.Log("-----------------------------------------------")
					if printErr := testPrintSocketInfo(t, testutils.GetUsedPortsList()...); printErr != nil {
						t.Log(printErr)
					}
					t.Log("-----------------------------------------------")
					panic(err)
				}
			}
		}
	}
}
