package sim

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	ocppws "github.com/lorenzodonini/ocpp-go/ws"
)

// wsConn wraps the library's websocket client (Basic auth, the ocpp1.6
// subprotocol and TLS come from it) for three things the library does not do:
//
//   - it keeps the library from reconnecting by itself: the simulator owns
//     reconnection (backoff, a fresh BootNotification, replay), so the library's
//     timer is set far beyond any run and every connection loss ends in Stop;
//   - abort closes the TCP connection abruptly, with no WebSocket close frame,
//     which is what the drop scenario and a hard reset need;
//   - Write cannot panic, and never overlaps a close the simulator itself
//     starts: the library closes its outgoing queue when a socket dies, and a
//     write racing with that would crash the process from inside the library's
//     dispatcher goroutine (it is also a data race the race detector reports).
//     Before the simulator closes a socket (abort, Stop) new writes are refused
//     and the ones in flight are given a moment to finish. A socket the other
//     side closes can still race inside the library: the recover below keeps
//     the process alive then (the connection is gone anyway);
//   - it reports the answers the charger writes to the CSMS's requests, so the
//     charger can answer a request before it sends anything caused by it.
type wsConn struct {
	inner   *ocppws.Client
	mu      sync.Mutex
	raw     net.Conn
	aborted bool
	// refusing and inflight keep a Write from overlapping the library closing
	// its outgoing queue (see closing).
	refusing atomic.Bool
	inflight atomic.Int32
	// onResponse is called for every CALLRESULT or CALLERROR the client writes
	// (the conn uses it to send nothing of its own before it has answered).
	onResponse func()
}

var _ ocppws.WsClient = (*wsConn)(nil)

// newWSConn prepares a client; ctx ends a connection attempt that is still
// dialing.
func newWSConn(ctx context.Context, user, password string, roots *x509.CertPool) *wsConn {
	inner := ocppws.NewTLSClient(&tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots})
	inner.SetBasicAuth(user, password)
	tc := ocppws.NewClientTimeoutConfig()
	tc.HandshakeTimeout = 10 * time.Second
	tc.RetryBackOffWaitMinimum = 10 * 365 * 24 * time.Hour
	tc.RetryBackOffRandomRange = 0
	inner.SetTimeoutConfig(tc)

	w := &wsConn{inner: inner}
	inner.AddOption(func(d *websocket.Dialer) {
		nd := &net.Dialer{Timeout: 10 * time.Second}
		d.NetDialContext = func(dctx context.Context, network, addr string) (net.Conn, error) {
			dctx, cancel := context.WithCancel(dctx)
			defer cancel()
			defer context.AfterFunc(ctx, cancel)()
			c, err := nd.DialContext(dctx, network, addr)
			if err != nil {
				return nil, err
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.aborted {
				_ = c.Close()
				return nil, errWriteClosed
			}
			w.raw = c
			return c, nil
		}
	})
	return w
}

// abort closes the TCP connection without a close handshake, and makes a
// connection still being dialed fail. It is safe to call at any time and more
// than once.
func (w *wsConn) abort() {
	w.closing()
	w.mu.Lock()
	w.aborted = true
	c := w.raw
	w.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

var errWriteClosed = errors.New("websocket is closed")

// Write queues data for the socket; a library panic on a closing socket
// becomes an error.
func (w *wsConn) Write(data []byte) (err error) {
	w.inflight.Add(1)
	defer w.inflight.Add(-1)
	defer func() {
		if recover() != nil {
			err = errWriteClosed
		}
		if w.onResponse != nil && isResponse(data) {
			w.onResponse()
		}
	}()
	if w.refusing.Load() {
		return errWriteClosed
	}
	return w.inner.Write(data)
}

// closing makes Write refuse new data and waits (briefly) for the writes that
// are already inside the library to return. Call it before closing the socket
// from this side.
func (w *wsConn) closing() {
	w.refusing.Store(true)
	deadline := time.Now().Add(500 * time.Millisecond)
	for w.inflight.Load() > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
}

// isResponse: an OCPP-J CALLRESULT ([3,...) or CALLERROR ([4,...).
func isResponse(data []byte) bool {
	return len(data) > 3 && data[0] == '[' && (data[1] == '3' || data[1] == '4') && data[2] == ','
}

func (w *wsConn) Start(url string) error      { return w.inner.Start(url) }
func (w *wsConn) StartWithRetries(url string) { w.inner.StartWithRetries(url) }
func (w *wsConn) Stop() {
	w.closing()
	w.inner.Stop()
}
func (w *wsConn) Errors() <-chan error                        { return w.inner.Errors() }
func (w *wsConn) SetMessageHandler(h func(data []byte) error) { w.inner.SetMessageHandler(h) }
func (w *wsConn) SetTimeoutConfig(c ocppws.ClientTimeoutConfig) {
	w.inner.SetTimeoutConfig(c)
}
func (w *wsConn) SetDisconnectedHandler(h func(err error)) { w.inner.SetDisconnectedHandler(h) }
func (w *wsConn) SetReconnectedHandler(h func())           { w.inner.SetReconnectedHandler(h) }
func (w *wsConn) IsConnected() bool                        { return w.inner.IsConnected() }
func (w *wsConn) AddOption(option interface{})             { w.inner.AddOption(option) }
func (w *wsConn) SetRequestedSubProtocol(subProto string)  { w.inner.SetRequestedSubProtocol(subProto) }
func (w *wsConn) SetBasicAuth(username, password string)   { w.inner.SetBasicAuth(username, password) }
func (w *wsConn) SetHeaderValue(key, value string)         { w.inner.SetHeaderValue(key, value) }
