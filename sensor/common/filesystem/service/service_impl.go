package service

import (
	"context"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/pkg/errors"
	sensorAPI "github.com/stackrox/rox/generated/internalapi/sensor"
	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/grpc/authz/idcheck"
	"github.com/stackrox/rox/pkg/logging"
	"github.com/stackrox/rox/pkg/sync"
	"github.com/stackrox/rox/sensor/common/filesystem/pipeline"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	log = logging.LoggerForModule()
)

// NewService creates a new streaming service with the fact agent. It should only be called once.
func NewService(pipeline *pipeline.Pipeline, activityChan chan *sensorAPI.FileActivity) Service {
	return &serviceImpl{
		pipeline:     pipeline,
		activityChan: activityChan,
		stopping:     make(chan struct{}),
	}
}

type serviceImpl struct {
	sensorAPI.UnimplementedFileActivityServiceServer
	pipeline     *pipeline.Pipeline
	activityChan chan *sensorAPI.FileActivity
	stopping     chan struct{}
	stopOnce     sync.Once
	handlersLock sync.Mutex
	handlers     sync.WaitGroup
}

func (s *serviceImpl) Stop() {
	s.stopOnce.Do(func() {
		concurrency.WithLock(&s.handlersLock, func() {
			close(s.stopping)
		})

		// Only the handlers write to activityChan, and no new ones can join.
		s.handlers.Wait()
		close(s.activityChan)
		s.pipeline.Stop()
	})
}

// RegisterServiceServer registers this service with the given gRPC Server.
func (s *serviceImpl) RegisterServiceServer(grpcServer *grpc.Server) {
	sensorAPI.RegisterFileActivityServiceServer(grpcServer, s)
}

// RegisterServiceHandler registers this service with the given gRPC Gateway endpoint.
func (s *serviceImpl) RegisterServiceHandler(_ context.Context, _ *runtime.ServeMux, _ *grpc.ClientConn) error {
	// There is no grpc gateway handler for fact
	return nil
}

func (s *serviceImpl) AuthFuncOverride(ctx context.Context, fullMethodName string) (context.Context, error) {
	return ctx, errors.Wrapf(idcheck.CollectorOnly().Authorized(ctx, fullMethodName), "file activity authorization for  %q", fullMethodName)
}

func (s *serviceImpl) registerHandler() bool {
	s.handlersLock.Lock()
	defer s.handlersLock.Unlock()
	select {
	case <-s.stopping:
		return false
	default:
		s.handlers.Add(1)
		return true
	}
}

func (s *serviceImpl) Communicate(stream sensorAPI.FileActivityService_CommunicateServer) error {
	if !s.registerHandler() {
		return status.Error(codes.Unavailable, "file activity service is stopping")
	}
	defer s.handlers.Done()
	return s.receiveMessages(stream)
}

func (s *serviceImpl) receiveMessages(stream sensorAPI.FileActivityService_CommunicateServer) error {
	log.Info("Starting file system stream server")
	ctx := stream.Context()
	type receiveResult struct {
		msg *sensorAPI.FileActivity
		err error
	}
	results := make(chan receiveResult)
	// An idle Recv is unblocked by gRPC when the handler returns. Don't wait
	// for the reader on shutdown, and don't let it write to activityChan.
	go func() {
		for {
			msg, err := stream.Recv()
			select {
			case <-ctx.Done():
				return
			case results <- receiveResult{msg: msg, err: err}:
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-s.stopping:
			return status.Error(codes.Unavailable, "file activity service is stopping")
		case <-ctx.Done():
			return errors.Wrap(ctx.Err(), "receiving file system activity message")
		case result := <-results:
			if result.err != nil {
				return errors.Wrap(result.err, "receiving file system activity message")
			}
			log.Debug("Got file activity: ", result.msg)
			select {
			case <-s.stopping:
				return status.Error(codes.Unavailable, "file activity service is stopping")
			case <-ctx.Done():
				return errors.Wrap(ctx.Err(), "forwarding file system activity message")
			case s.activityChan <- result.msg:
			}
		}
	}
}
