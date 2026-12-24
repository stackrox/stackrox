package grpc

import (
	"crypto/tls"
	"net"

	"github.com/stackrox/rox/pkg/concurrency"
	"github.com/stackrox/rox/pkg/sync"
)

// grpcConnections includes accepted connections that grpc-go is still
// initializing. Server.Stop waits for those before it closes its transports.
type grpcConnections struct {
	mu   sync.Mutex
	open map[*grpcConn]struct{}
}

func (c *grpcConnections) closeAll() {
	open := concurrency.WithLock1(&c.mu, func() map[*grpcConn]struct{} {
		open := c.open
		c.open = nil
		return open
	})
	for conn := range open {
		conn.abort()
	}
}

type grpcListener struct {
	net.Listener
	conns *grpcConnections
}

func (l grpcListener) Accept() (net.Conn, error) {
	raw, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	conn := &grpcConn{Conn: raw, conns: l.conns}
	l.conns.mu.Lock()
	defer l.conns.mu.Unlock()
	if l.conns.open == nil {
		conn.abort()
		return nil, net.ErrClosed
	}
	l.conns.open[conn] = struct{}{}
	return conn, nil
}

type grpcConn struct {
	net.Conn
	conns *grpcConnections
}

func (c *grpcConn) Close() error {
	err := c.Conn.Close()
	concurrency.WithLock(&c.conns.mu, func() { delete(c.conns.open, c) })
	return err
}

func (c *grpcConn) abort() {
	// Bypass TLS close_notify to interrupt any pending handshake or write.
	if tlsConn, ok := c.Conn.(*tls.Conn); ok {
		_ = tlsConn.NetConn().Close()
	} else {
		_ = c.Conn.Close()
	}
}
