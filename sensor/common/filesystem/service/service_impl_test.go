package service

import (
	"context"
	"net"
	"testing"
	"time"

	sensorAPI "github.com/stackrox/rox/generated/internalapi/sensor"
	"github.com/stackrox/rox/pkg/testutils/goleak"
	"github.com/stackrox/rox/sensor/common/filesystem/pipeline"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/emptypb"
)

type observedRecvStream struct {
	grpc.ServerStream
	recvStarted chan<- struct{}
	recvDone    chan<- struct{}
}

func (s observedRecvStream) RecvMsg(msg any) error {
	close(s.recvStarted)
	defer close(s.recvDone)
	return s.ServerStream.RecvMsg(msg)
}

func TestStopWhileCommunicateIsIdle(t *testing.T) {
	goleak.AssertNoGoroutineLeaks(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	activityChan := make(chan *sensorAPI.FileActivity)
	svc := NewService(pipeline.NewFileSystemPipeline(nil, nil, activityChan, nil), activityChan)
	t.Cleanup(svc.Stop)

	recvStarted := make(chan struct{})
	recvDone := make(chan struct{})
	server := grpc.NewServer(grpc.StreamInterceptor(func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		return handler(srv, observedRecvStream{ServerStream: stream, recvStarted: recvStarted, recvDone: recvDone})
	}))
	svc.RegisterServiceServer(server)
	t.Cleanup(server.Stop)
	listener := bufconn.Listen(1024 * 1024)
	go func() { _ = server.Serve(listener) }()

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	stream, err := sensorAPI.NewFileActivityServiceClient(conn).Communicate(ctx)
	require.NoError(t, err)

	select {
	case <-recvStarted:
	case <-ctx.Done():
		t.Fatal("server did not start receiving")
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		svc.Stop()
		server.GracefulStop()
	}()
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("shutdown waited for the idle client")
	}
	select {
	case <-recvDone:
	case <-ctx.Done():
		t.Fatal("server receive did not unblock")
	}

	// Read the status without closing the sending side first.
	err = stream.RecvMsg(&emptypb.Empty{})
	require.Equal(t, codes.Unavailable, status.Code(err), "%v", err)
	require.NoError(t, ctx.Err())
}
