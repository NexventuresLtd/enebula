package ocpp

import (
	"context"
	"time"

	"github.com/gorilla/websocket"
)

// monitor checks every Cfg.HeartbeatInterval for chargers that have been
// silent (no frame, no ping) for longer than Cfg.OfflineAfter and closes
// them. Closing goes through the normal teardown, so the charger is marked
// offline (chargers.connected, charger_connections, Redis) and
// Sink.OnDisconnected is called exactly once, as for any other close.
func (g *Gateway) monitor(ctx context.Context) {
	tick, stop := g.newTicker(g.cfg.HeartbeatInterval)
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			g.closeSilent()
		}
	}
}

// closeSilent closes every current connection silent for > OfflineAfter
// (by the injected clock).
func (g *Gateway) closeSilent() {
	now := g.clock.Now()
	for _, c := range g.reg.currentAll() {
		last := time.Unix(0, c.lastSeen.Load())
		if now.Sub(last) > g.cfg.OfflineAfter {
			g.log.Warn().Str("charger_id", c.chargerID.String()).Dur("silent_for", now.Sub(last)).
				Msg("ocpp: charger silent too long; closing its connection")
			c.close(websocket.CloseGoingAway, "heartbeat_timeout")
		}
	}
}
