package ocpp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	ocppws "github.com/lorenzodonini/ocpp-go/ws"
)

// Transport limits.
const (
	maxMessageBytes   = 64 << 10 // a bigger frame closes the connection (1009)
	writeWait         = 10 * time.Second
	handshakeTimeout  = 10 * time.Second
	readHeaderTimeout = 10 * time.Second
	shutdownWait      = 10 * time.Second
	readTimeout       = 15 * time.Second
	idleTimeout       = 30 * time.Second
)

// handledActions are the inbound actions with a gateway handler.
var handledActions = map[string]bool{
	"Authorize": true, "BootNotification": true, "DataTransfer": true, "Heartbeat": true, "MeterValues": true,
	"StartTransaction": true, "StopTransaction": true, "StatusNotification": true,
	"DiagnosticsStatusNotification": true, "FirmwareStatusNotification": true,
}

// errNotWritable is returned by Write when a connection is gone or stuck.
var errNotWritable = errors.New("ocpp: connection is not writable")

// wsServer is the gateway's implementation of the ocpp-go ws.WsServer
// interface, which ocppj.NewServer accepts in place of the library's own
// ws.Server. The library server cannot do what the gateway must: bind a host
// address (it only takes a port), refuse before the upgrade with 403/429/400
// (its checks answer 401 or upgrade and then close), cap the frame size,
// replace an older connection of the same charger (it refuses the newer one),
// and tell connections of the same charger apart. Everything above the socket
// (OCPP-J framing, validation, request queue and timeouts, the 1.6 message
// types) is still the library's.
type wsServer struct {
	g        *Gateway
	ln       net.Listener
	httpSrv  *http.Server
	upgrader websocket.Upgrader

	messageHandler func(ocppws.Channel, []byte) error
	newClient      func(ocppws.Channel)
	disconnected   func(ocppws.Channel)

	conns    sync.WaitGroup // read and write pumps
	mu       sync.Mutex     // orders conns.Add against Stop's Wait
	stopping bool
	ready    chan struct{}
	errC     chan error
}

var _ ocppws.WsServer = (*wsServer)(nil)

func newWSServer(g *Gateway, ln net.Listener) *wsServer {
	s := &wsServer{g: g, ln: ln, ready: make(chan struct{}), errC: make(chan error, 1)}
	s.upgrader = websocket.Upgrader{
		HandshakeTimeout: handshakeTimeout,
		Subprotocols:     []string{subprotocolOCPP16},
		// Chargers are not browsers: an Origin header, if any, is not a
		// credential and does not change what the Basic credentials allow.
		CheckOrigin: func(*http.Request) bool { return true },
	}
	s.httpSrv = &http.Server{
		Handler:           http.HandlerFunc(s.handle),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout, // upgrade requests only: hijacked sockets set their own deadlines
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          nil,
	}
	return s
}

// Start serves on the listener the gateway opened (port and path are not
// used: the address comes from Cfg.OCPPAddr and the path is fixed). It blocks
// until Stop.
func (s *wsServer) Start(int, string) {
	close(s.ready)
	if err := s.httpSrv.Serve(s.ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		select {
		case s.errC <- err:
		default:
		}
	}
}

// Stop closes the listener and every connection and waits for them to end.
func (s *wsServer) Stop() {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownWait)
	defer cancel()
	_ = s.httpSrv.Shutdown(ctx)
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	for _, c := range s.g.reg.shut() {
		c.close(websocket.CloseGoingAway, "server_shutdown")
	}
	done := make(chan struct{})
	go func() { s.conns.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		s.g.log.Error().Msg("ocpp: connections did not close in time")
	}
}

func (s *wsServer) StopConnection(id string, ce websocket.CloseError) error {
	c := s.g.reg.byKeyGet(id)
	if c == nil {
		return fmt.Errorf("ocpp: no connection %s", id)
	}
	c.close(ce.Code, "stopped")
	return nil
}

func (s *wsServer) Errors() <-chan error                                   { return s.errC }
func (s *wsServer) SetMessageHandler(h func(ocppws.Channel, []byte) error) { s.messageHandler = h }
func (s *wsServer) SetNewClientHandler(h func(ocppws.Channel))             { s.newClient = h }
func (s *wsServer) SetDisconnectedClientHandler(h func(ocppws.Channel))    { s.disconnected = h }
func (s *wsServer) SetTimeoutConfig(ocppws.ServerTimeoutConfig)            {}
func (s *wsServer) AddSupportedSubprotocol(string)                         {} // ocpp1.6 only, fixed
func (s *wsServer) SetBasicAuthHandler(func(string, string) bool)          {} // admit() does it
func (s *wsServer) SetCheckOriginHandler(func(*http.Request) bool)         {}
func (s *wsServer) SetCheckClientHandler(func(string, *http.Request) bool) {}
func (s *wsServer) Addr() *net.TCPAddr                                     { a, _ := s.ln.Addr().(*net.TCPAddr); return a }
func (s *wsServer) Connections(string) *ocppws.WebSocket                   { return nil }

// Write queues data for the connection with this key. It never blocks: a
// full queue means the charger stopped reading, and the connection is closed.
func (s *wsServer) Write(key string, data []byte) error {
	c := s.g.reg.byKeyGet(key)
	if c == nil {
		return errNotWritable
	}
	select {
	case <-c.done:
		return errNotWritable
	default:
	}
	// An answer to the call holding the connection's turn passes it on
	// (written or not: a failed write closes the connection anyway).
	if f := parseFrame(data); f.ok && (f.typ == 3 || f.typ == 4) {
		defer c.answered(f.id)
	}
	select {
	case c.out <- data:
		s.g.events.add(eventFromFrame(c, "out", data))
		return nil
	default:
		c.close(websocket.CloseTryAgainLater, "write_queue_full")
		return errNotWritable
	}
}

// handle is the HTTP entry point: admission, upgrade, registration.
func (s *wsServer) handle(w http.ResponseWriter, r *http.Request) {
	// The cap counts upgrades in progress too (they cost a bcrypt check).
	if s.g.active.Add(1) > int64(s.g.cfg.OCPPMaxConnections) {
		s.g.active.Add(-1)
		refuse(w, refusal{status: http.StatusServiceUnavailable, retryAfter: 30 * time.Second})
		return
	}
	registered := false
	defer func() {
		if !registered {
			s.g.active.Add(-1)
		}
	}()
	adm, refused := s.g.admit(r)
	if refused != nil {
		refuse(w, *refused)
		return
	}
	ws, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // the upgrader has answered (400) already
	}
	if ws.Subprotocol() != subprotocolOCPP16 { // cannot happen after admit; never serve without it
		_ = ws.Close()
		return
	}
	ws.SetReadLimit(maxMessageBytes)
	c := newConn(uuid.NewString(), adm.charger.id, adm.identity, adm.charger.simulated, ws)
	c.remoteIP, c.userAgent = adm.clientIP, adm.userAgent
	c.lastSeen.Store(s.g.clock.Now().UnixNano())

	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		_ = ws.Close()
		return
	}
	s.conns.Add(2)
	s.mu.Unlock()
	if !s.g.connectionOpened(c, s.newClient) {
		s.conns.Done()
		s.conns.Done()
		_ = ws.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "try again later"), time.Now().Add(writeWait))
		_ = ws.Close()
		return
	}
	registered = true // released at the end of teardown
	go s.writePump(c)
	go s.readPump(c)
}

func (s *wsServer) readDeadline() time.Time {
	return time.Now().Add(s.g.cfg.OfflineAfter + s.g.cfg.HeartbeatInterval)
}

func (s *wsServer) readPump(c *conn) {
	defer s.conns.Done()
	defer s.teardown(c)
	_ = c.ws.SetReadDeadline(s.readDeadline())
	c.ws.SetPingHandler(func(appData string) error {
		s.g.seen(c)
		_ = c.ws.SetReadDeadline(s.readDeadline())
		err := c.ws.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(writeWait))
		if errors.Is(err, websocket.ErrCloseSent) {
			return nil
		}
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return nil
		}
		return err
	})
	for {
		typ, data, err := c.ws.ReadMessage()
		if err != nil {
			if errors.Is(err, websocket.ErrReadLimit) {
				c.close(websocket.CloseMessageTooBig, "message_too_big")
			}
			return
		}
		_ = c.ws.SetReadDeadline(s.readDeadline())
		if typ != websocket.TextMessage {
			continue // OCPP-J is text only
		}
		s.g.seen(c)
		ok, abusive := c.bucket.allow(time.Now())
		if !ok {
			if abusive {
				s.g.events.add(eventRow{chargerID: &c.chargerID, identity: c.identity, direction: "in",
					action: "message_flood", payload: []byte(`{}`), simulated: c.simulated})
				c.close(websocket.ClosePolicyViolation, "message_flood")
				return
			}
			s.refuseFlood(c, data) // refused frames are not stored one by one
			continue
		}
		s.g.events.add(eventFromFrame(c, "in", data))
		if s.messageHandler == nil {
			continue
		}
		// A call that reaches one of our handlers waits for the previous one
		// to end (the library runs each handler in its own goroutine), so a
		// charger's calls are handled one at a time, in order.
		f := parseFrame(data)
		gated := f.ok && f.typ == 2 && handledActions[f.action]
		if gated && !c.takeTurn(f.id) {
			return
		}
		if f.ok && (f.typ == 3 || f.typ == 4) {
			c.respMu.Lock()
			_ = s.messageHandler(c, data)
			c.respMu.Unlock()
			continue
		}
		if err := s.messageHandler(c, data); err != nil && gated {
			c.answered(f.id) // refused by the library: no handler will run
		}
	}
}

// refuseFlood answers a CALL that exceeded the rate with a CALLERROR.
func (s *wsServer) refuseFlood(c *conn, data []byte) {
	f := parseFrame(data)
	if !f.ok || f.typ != 2 {
		return
	}
	msg := mustJSON([]any{4, f.id, "GenericError", "Rate limit exceeded; slow down", map[string]any{}})
	select {
	case c.out <- msg:
	default:
		c.close(websocket.CloseTryAgainLater, "write_queue_full")
	}
}

func (s *wsServer) writePump(c *conn) {
	defer s.conns.Done()
	for {
		select {
		case data := <-c.out:
			if hook := s.g.testHookBeforeWrite.Load(); hook != nil {
				(*hook)(c)
			}
			_ = c.ws.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.ws.WriteMessage(websocket.TextMessage, data); err != nil {
				c.close(websocket.CloseGoingAway, "write_failed")
				_ = c.ws.Close()
				return
			}
		case <-c.closing:
			code := c.closeCode
			if code == 0 {
				code = websocket.CloseNormalClosure
			}
			_ = c.ws.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(code, c.closeReason), time.Now().Add(writeWait))
			_ = c.ws.Close()
			return
		case <-c.done:
			return
		}
	}
}

// teardown runs once, when the read side ends: the library forgets the
// connection (failing its pending commands), then the gateway records it.
func (s *wsServer) teardown(c *conn) {
	c.teardownOnce.Do(func() {
		select {
		case <-c.closing: // we ended it: make sure the close frame goes out first
			_ = c.ws.WriteControl(websocket.CloseMessage,
				websocket.FormatCloseMessage(c.closeCode, c.closeReason), time.Now().Add(writeWait))
		default:
		}
		close(c.done)
		_ = c.ws.Close()
		if hook := s.g.testHookTeardown.Load(); hook != nil {
			(*hook)(c)
		}
		if s.disconnected != nil {
			s.disconnected(c)
		}
		s.g.connectionClosed(c)
		s.g.active.Add(-1)
		close(c.finished)
	})
}
