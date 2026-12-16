// Command api runs the Enebula Charge HTTP API.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/enebula/charge/internal/admin"
	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/geo"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/mail"
	"github.com/enebula/charge/internal/notify"
	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/partner"
	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/payments/intouchpay"
	"github.com/enebula/charge/internal/payments/nexpay"
	"github.com/enebula/charge/internal/payments/simulator"
	"github.com/enebula/charge/internal/qr"
	"github.com/enebula/charge/internal/realtime"
	"github.com/enebula/charge/internal/receipts"
	"github.com/enebula/charge/internal/retention"
	"github.com/enebula/charge/internal/server"
	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/tariff"
	"github.com/enebula/charge/internal/wallet"
)

const shutdownTimeout = 10 * time.Second

// stalledStartEvery is how often sessions that never started are failed.
const stalledStartEvery = 5 * time.Second

// redisLog sends go-redis's internal messages (dial failures and the like)
// through the JSON logger instead of the standard library's plain-text one.
type redisLog struct{ l zerolog.Logger }

func (r redisLog) Printf(_ context.Context, format string, v ...any) {
	r.l.Warn().Str("component", "go-redis").Msgf(format, v...)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "api:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	if problems := cfg.ProductionProblems(); len(problems) > 0 {
		fmt.Fprintln(os.Stderr, "api: refusing to start with an unsafe production configuration:")
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, "  - "+p)
		}
		os.Exit(1)
	}

	zerolog.TimestampFunc = func() time.Time { return time.Now().UTC() }
	logger := server.NewLogger(cfg, os.Stdout)
	log.Logger = logger
	redis.SetLogger(redisLog{logger})

	rdb, err := redisClient(cfg, logger)
	if err != nil {
		return err
	}
	if rdb != nil {
		defer func() { _ = rdb.Close() }()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// runCtx also ends when the OCPP gateway fails, which stops the HTTP server.
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	var (
		ocppErr error
		ocppWG  sync.WaitGroup
	)

	// Production always has a DATABASE_URL (ProductionProblems); development
	// may run without one, with /health reporting db:false and no auth routes.
	var (
		pool          *pgxpool.Pool
		mounts        []server.Mount
		closeRealtime = func() {}
	)
	if cfg.DatabaseURL == "" {
		logger.Warn().Msg("DATABASE_URL is empty; running without a database, auth, wallet, network admin, discovery and QR routes and the OCPP gateway are disabled (development only)")
	} else {
		if pool, err = db.Open(ctx, cfg.DatabaseURL); err != nil {
			return err
		}
		defer pool.Close()

		svc, err := bootstrapIdentity(ctx, cfg, pool, rdb, logger)
		if err != nil {
			return err
		}
		mods := modules{identity: svc}

		if sender := mailSender(cfg, logger); sender != nil {
			// Stops, and is waited for, before the pool closes.
			mailCtx, stopMail := context.WithCancel(ctx)
			var mailWG sync.WaitGroup
			defer mailWG.Wait()
			defer stopMail()
			worker := &notify.Worker{Pool: pool, Mail: sender, BaseURL: cfg.PublicBaseURL, Ops: cfg.OpsAdminEmail, Log: logger}
			mailWG.Go(func() { worker.Run(mailCtx) })
			defer svc.WaitMail()
		}

		walletSvc, err := wallet.NewService(wallet.Options{Pool: pool, Clock: clock.Real})
		if err != nil {
			return err
		}
		mods.wallet = walletSvc

		// The retention purge (one-time codes, sign-in tokens) stops, and is
		// waited for, before the pool closes.
		retCtx, stopRetention := context.WithCancel(ctx)
		var retWG sync.WaitGroup
		defer retWG.Wait()
		defer stopRetention()
		if err := startRetention(retCtx, &retWG, pool, cfg, logger); err != nil {
			return err
		}

		stationSvc, err := stations.NewService(stations.Options{Pool: pool, Clock: clock.Real})
		if err != nil {
			return err
		}
		tariffSvc, err := tariff.NewService(tariff.Options{Pool: pool, Clock: clock.Real})
		if err != nil {
			return err
		}
		qrSvc, err := qr.NewService(qr.Options{Pool: pool})
		if err != nil {
			return err
		}
		mods.stations, mods.tariff, mods.geo, mods.qr = stationSvc, tariffSvc, geo.Detect(ctx, pool), qrSvc

		// Realtime (Task 16): the bridge is assigned below, before any
		// worker, gateway or request can produce a change.
		var bridge *realtime.Bridge
		relay := realtime.NewRelay(logger, 0)

		// Charging sessions. The service is the gateway's SessionSink and
		// sends its commands through the gateway (GatewayCommander); the
		// reference is filled before anything can send. The receipt issuer
		// runs inside the settlement transaction.
		receiptSvc, err := receipts.NewService(receipts.Options{Pool: pool, Clock: clock.Real, VATRegistered: cfg.VATRegistered})
		if err != nil {
			return err
		}
		gwRef := &gatewayRef{}
		sessionSvc, err := sessions.NewService(sessions.Options{Pool: pool, Wallet: walletSvc, QR: qrSvc,
			Commander: sessions.GatewayCommander(gwRef), Receipts: receiptSvc,
			Clock: clock.Real, Cfg: cfg, Logger: &logger,
			OnChange: func(id uuid.UUID) { bridge.SessionChanged(id) }})
		if err != nil {
			return err
		}
		defer sessionSvc.Close() // after its workers and the gateway stopped (defers run last-in first-out)
		mods.sessions, mods.receipts = sessionSvc, receiptSvc

		// Admin command center (Task 18): remote start/stop go through the
		// sessions service; reset and change-availability through the
		// gateway (gwRef, filled below before any request is served).
		adminSvc, err := admin.NewService(admin.Options{Pool: pool, Clock: clock.Real, OfflineAfter: cfg.OfflineAfter,
			Identity: svc, Wallet: walletSvc, Stations: stationSvc, Sessions: sessionSvc, Receipts: receiptSvc, Commander: gwRef,
			Logger: &logger})
		if err != nil {
			return err
		}
		mods.admin = adminSvc

		partnerSvc, err := partner.NewService(partner.Options{Pool: pool, Clock: clock.Real, Stations: stationSvc,
			OfflineAfter: cfg.OfflineAfter})
		if err != nil {
			return err
		}
		mods.partner = partnerSvc

		hub, err := realtime.NewHub(realtime.Options{
			Access: realtime.DBAccess{Identity: svc, Sessions: sessionSvc, Stations: stationSvc, OfflineAfter: cfg.OfflineAfter},
			Clock:  clock.Real, Log: logger, MaxConnsPerUser: cfg.WSMaxConnsPerUser, MaxConns: cfg.WSMaxConns,
			MaxLifetime: cfg.WSMaxLifetime,
		})
		if err != nil {
			return err
		}
		bridge = realtime.NewBridge(hub, relay, sessionSvc,
			realtime.StationConnectors{Pool: pool, Stations: stationSvc, OfflineAfter: cfg.OfflineAfter})
		mods.realtime = realtimeMount(cfg, hub, rdb, logger)
		// The relay stops (and is waited for) before the pool closes; the
		// sockets are closed right after the HTTP server stops (closeRealtime).
		relayCtx, stopRelay := context.WithCancel(ctx)
		var relayWG sync.WaitGroup
		defer relayWG.Wait()
		defer stopRelay()
		relayWG.Go(func() { relay.Run(relayCtx) })
		closeRealtime = func() {
			sctx, cancel := context.WithTimeout(context.Background(), realtimeShutdown)
			defer cancel()
			if err := hub.Close(sctx); err != nil {
				logger.Warn().Err(err).Msg("realtime: sockets did not all close in time")
			}
		}

		paySvc, err := buildPayments(cfg, pool, rdb, walletSvc, logger, bridge.PaymentChanged)
		if err != nil {
			return err
		}
		mods.payments = paySvc
		if paySvc != nil {
			// The worker stops (and is waited for) before the pool closes.
			workerCtx, stopWorker := context.WithCancel(ctx)
			var wg sync.WaitGroup
			defer wg.Wait()
			defer stopWorker()
			wg.Go(func() { payments.NewWorker(paySvc, cfg.ReconcileInterval, logger).Run(workerCtx) })
		}

		mounts = apiMounts(mods, rdb)

		// The gateway's sink is the sessions service, wrapped so connector
		// status changes are announced on station:<id> after the sessions
		// service has handled them.
		gw := newGateway(cfg, pool, rdb, stationSvc, bridge.Sink(sessionSvc), logger)
		gwRef.g = gw

		// Session workers: the watchdog (limits, every 5 s), the reconciler
		// (interrupted sessions and orphan transactions, every
		// ReconcileInterval) and the stalled-start expiry (every 5 s). They
		// stop, and are waited for, before the service closes.
		sessCtx, stopSessions := context.WithCancel(ctx)
		var sessWG sync.WaitGroup
		defer sessWG.Wait()
		defer stopSessions()
		sessWG.Go(func() { sessionSvc.RunWatchdog(sessCtx) })
		sessWG.Go(func() { sessionSvc.RunReconciler(sessCtx, cfg.ReconcileInterval) })
		sessWG.Go(func() { sessions.NewWorker(sessionSvc, stalledStartEvery, &logger).Run(sessCtx) })

		// The gateway stops (and is waited for) before the session workers,
		// the session service and the pool.
		ocppDone := startOCPP(runCtx, gw, logger)
		defer ocppWG.Wait()
		defer cancelRun()
		ocppWG.Go(func() {
			if err := <-ocppDone; err != nil {
				ocppErr = err
				cancelRun()
			}
		})
	}

	app := server.New(server.Deps{Cfg: cfg, Pool: pool, Redis: rdb, Clock: clock.Real, Logger: &logger}, mounts...)

	logger.Info().Str("addr", cfg.HTTPAddr).Str("env", cfg.Env).Msg("api listening")
	err = app.Listen(cfg.HTTPAddr, fiber.ListenConfig{
		DisableStartupMessage: true,
		GracefulContext:       runCtx,
		ShutdownTimeout:       shutdownTimeout,
	})
	cancelRun()
	// Upgraded sockets are not the HTTP server's any more: close them
	// (1001) and wait for them, before the relay, the gateway and the pool.
	closeRealtime()
	ocppWG.Wait()
	if err != nil {
		return err
	}
	if ocppErr != nil {
		return ocppErr
	}
	logger.Info().Msg("api stopped")
	return nil
}

// startRetention builds the retention purge service and runs its worker on wg
// until ctx ends.
func startRetention(ctx context.Context, wg *sync.WaitGroup, pool *pgxpool.Pool, cfg config.Config, logger zerolog.Logger) error {
	svc, err := retention.NewService(retention.Options{Pool: pool, Clock: clock.Real,
		OTPRetention: cfg.OTPRetention, TokenRetention: cfg.TokenRetention, Logger: logger})
	if err != nil {
		return err
	}
	wg.Go(func() { retention.NewWorker(svc, cfg.RetentionInterval, logger).Run(ctx) })
	return nil
}

// modules are the services whose routes the API serves.
type modules struct {
	identity *identity.Service
	wallet   *wallet.Service
	payments *payments.Service // nil: the payment routes answer 503 payments_unavailable
	stations *stations.Service
	tariff   *tariff.Service
	geo      geo.Repo
	qr       *qr.Service
	sessions *sessions.Service
	receipts *receipts.Service
	admin    *admin.Service
	partner  *partner.Service
	realtime server.Mount
}

// apiMounts lists every route module of the API, identity first (Require
// depends on its middleware). TestEveryAuthenticatedRouteGoesThroughRequire
// probes every route this returns.
func apiMounts(m modules, rdb *redis.Client) []server.Mount {
	out := []server.Mount{identity.Mount(m.identity), wallet.Mount(m.wallet, rdb)}
	if m.payments == nil {
		out = append(out, payments.MountUnavailable())
	} else {
		out = append(out, payments.Mount(m.payments))
	}
	return append(out, stations.Mount(m.stations), tariff.Mount(m.tariff),
		stations.MountPublic(m.stations, m.geo, rdb), qr.Mount(m.qr, m.stations, rdb),
		sessions.Mount(m.sessions, rdb), receipts.Mount(m.receipts),
		admin.Mount(m.admin), partner.Mount(m.partner), m.realtime)
}

// gatewayRef lets the sessions service (built first: it is the gateway's
// sink) send commands through the gateway built after it. g is set before
// any worker, request or charger can use it.
type gatewayRef struct{ g *ocpp.Gateway }

func (r *gatewayRef) RemoteStart(ctx context.Context, chargerID uuid.UUID, connectorNo int, idTag string) error {
	return r.g.RemoteStart(ctx, chargerID, connectorNo, idTag)
}

func (r *gatewayRef) RemoteStop(ctx context.Context, chargerID uuid.UUID, ocppTxID int) error {
	return r.g.RemoteStop(ctx, chargerID, ocppTxID)
}

func (r *gatewayRef) Reset(ctx context.Context, chargerID uuid.UUID, hard bool) error {
	return r.g.Reset(ctx, chargerID, hard)
}

func (r *gatewayRef) ChangeAvailability(ctx context.Context, chargerID uuid.UUID, connectorNo int, available bool) error {
	return r.g.ChangeAvailability(ctx, chargerID, connectorNo, available)
}

// newGateway builds the OCPP 1.6J gateway with the sessions service as its
// sink. Rotating a charger's credentials drops its live connection (R81).
func newGateway(cfg config.Config, pool *pgxpool.Pool, rdb *redis.Client, st *stations.Service,
	sink ocpp.SessionSink, logger zerolog.Logger) *ocpp.Gateway {
	gw := ocpp.New(ocpp.Deps{Pool: pool, Cfg: cfg, Clock: clock.Real, Sink: sink, Redis: rdb,
		Log: logger, Verifier: st})
	st.SetOnCredentialsRotated(func(ctx context.Context, id uuid.UUID) {
		if err := gw.Disconnect(ctx, id); err != nil {
			logger.Warn().Err(err).Str("charger_id", id.String()).Msg("ocpp: could not drop the connection after a credential rotation")
		}
	})
	return gw
}

// startOCPP runs the gateway on cfg.OCPPAddr until ctx ends and returns a
// channel with Start's result. It logs one line with the listen address.
func startOCPP(ctx context.Context, gw *ocpp.Gateway, logger zerolog.Logger) <-chan error {
	done := make(chan error, 1)
	go func() { done <- gw.Start(ctx) }()
	go func() {
		select {
		case <-gw.Ready():
			logger.Info().Str("addr", gw.Addr()).Msg("ocpp gateway listening")
		case <-ctx.Done():
		}
	}()
	return done
}

// buildPayments builds the payments service with its channel registry:
//
//   - mtn_momo -> the default provider: NexPay (PAYMENT_DEFAULT=nexpay with
//     NEXPAY_KEY_ID; production always has one, ProductionProblems) or the
//     simulator (PAYMENT_DEFAULT=simulator, development only);
//   - airtel_money -> IntouchPay when its credentials are all set, else the
//     simulator when it is the default, else nothing (channel_unavailable).
//     Airtel is never routed to NexPay (it collects MTN only).
//
// A provider that cannot be built (a malformed NexPay key, a bad base URL)
// stops the boot; so does a simulator in production. With no provider at all
// it returns nil: the payment routes answer 503 payments_unavailable.
func buildPayments(cfg config.Config, pool *pgxpool.Pool, rdb *redis.Client, ws *wallet.Service, logger zerolog.Logger,
	onStatusChange func(payments.Payment)) (*payments.Service, error) {
	providers := map[payments.Channel]payments.Provider{}
	var sim *simulator.Provider
	switch {
	case cfg.PaymentDefault == "simulator":
		if cfg.IsProduction() {
			return nil, errors.New("PAYMENT_DEFAULT is simulator; the simulator must not run in production")
		}
		sim = simulator.New(clock.Real, cfg.SimulatorPaymentDelay)
		providers[payments.ChannelMTNMoMo] = sim
		logger.Warn().Dur("delay", cfg.SimulatorPaymentDelay).Msg("simulated payments enabled (development only)")
	case cfg.NexPay.KeyID != "" || cfg.IsProduction():
		client, err := nexpay.NewClient(nexpay.Config{
			BaseURL: cfg.NexPay.BaseURL, KeyID: cfg.NexPay.KeyID,
			PrivateKey: cfg.NexPay.PrivateKey, WebhookKey: cfg.NexPay.WebhookKey,
		}, nil, clock.Real, nexpay.WithLogger(logger))
		if err != nil {
			return nil, err
		}
		providers[payments.ChannelMTNMoMo] = payments.NewNexPayProvider(client, logger)
		logger.Info().Str("nexpay_env", client.KeyEnvironment()).Msg("NexPay payments enabled for MTN MoMo")
	default:
		logger.Warn().Msg("NEXPAY_KEY_ID is empty; MTN MoMo top-ups are unavailable (development only)")
	}
	switch {
	case cfg.IntouchPay.Configured():
		ip, err := intouchpay.New(cfg.IntouchPay, nil, clock.Real, intouchpay.WithLogger(logger))
		if err != nil {
			return nil, err
		}
		providers[payments.ChannelAirtelMoney] = ip
		logger.Info().Msg("IntouchPay payments enabled for Airtel Money")
	case sim != nil:
		providers[payments.ChannelAirtelMoney] = sim
	}
	if len(providers) == 0 {
		logger.Warn().Msg("no payment provider is configured; payment routes answer 503 payments_unavailable (development only)")
		return nil, nil
	}
	return payments.NewService(payments.Options{
		Pool: pool, Wallet: ws, Redis: rdb, Clock: clock.Real, Logger: &logger,
		MinTopupRWF: cfg.MinTopupRWF, Providers: providers, OnStatusChange: onStatusChange,
	})
}

// realtimeShutdown bounds the wait for the client sockets to close.
const realtimeShutdown = 5 * time.Second

// realtimeMount builds the realtime routes. Without Redis there are no
// tickets: the routes answer 503 realtime_unavailable and clients poll.
// Browsers may open the socket from CORS_ORIGINS and from PUBLIC_BASE_URL.
func realtimeMount(cfg config.Config, hub *realtime.Hub, rdb *redis.Client, logger zerolog.Logger) server.Mount {
	var tickets *realtime.Tickets
	if rdb != nil {
		t, err := realtime.NewTickets(rdb, cfg.WSTicketTTL)
		if err == nil {
			tickets = t
		}
	} else {
		logger.Warn().Msg("realtime: no Redis client; live updates are unavailable (development only)")
	}
	origins := append([]string{cfg.PublicBaseURL}, cfg.CORSOrigins...)
	return realtime.Mount(realtime.MountOptions{Hub: hub, Tickets: tickets, Origins: origins, Limiter: rdb})
}

// redisClient builds the Redis client (it connects lazily). An unparsable
// REDIS_URL stops a production boot; development continues without Redis.
// The URL can embed a password, so it is never logged or returned.
func redisClient(cfg config.Config, logger zerolog.Logger) (*redis.Client, error) {
	opts, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		if cfg.IsProduction() {
			return nil, errors.New("REDIS_URL is not a valid Redis URL; production needs Redis")
		}
		logger.Warn().Msg("REDIS_URL is not a valid Redis URL; running without Redis")
		return nil, nil
	}
	return redis.NewClient(opts), nil
}

// mailSender is the SMTP sender, or nil when SMTP is not configured (or is
// configured wrongly, which is logged and leaves e-mail off).
func mailSender(cfg config.Config, logger zerolog.Logger) mail.Sender {
	mc := mail.Config(cfg.SMTP)
	if !mc.Configured() {
		return nil
	}
	s, err := mail.NewSMTP(mc)
	if err != nil {
		logger.Error().Err(err).Msg("e-mail is off: check the SMTP settings")
		return nil
	}
	return s
}

// bootstrapIdentity builds the identity service and ensures the ops admin.
// An error (for example OPS_ADMIN_EMAIL owned by a non-admin account) stops
// the boot. There is no SMS provider (R107(3)): customers sign in with phone
// number and password, and one-time codes exist only in development with
// OTP_DEV_ECHO (the LogSender logs them and the API echoes them; NewService
// refuses it in production). Otherwise /auth/otp/request answers 503
// otp_unavailable. The bcrypt cost is the production default (12).
func bootstrapIdentity(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, rdb *redis.Client, logger zerolog.Logger) (*identity.Service, error) {
	var sender identity.Sender
	if cfg.OTPDevEcho && !cfg.IsProduction() {
		sender = identity.LogSender{Logger: logger}
	}
	svc, err := identity.NewService(identity.Options{
		Cfg: cfg, Pool: pool, Redis: rdb, Clock: clock.Real, Sender: sender, Logger: &logger,
		Mail: mailSender(cfg, logger),
	})
	if err != nil {
		return nil, err
	}
	if err := svc.EnsureOpsAdmin(ctx, cfg.OpsAdminEmail, cfg.OpsAdminPassword); err != nil {
		return nil, err
	}
	return svc, nil
}
