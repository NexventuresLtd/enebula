// Command ocpp-sim is a SIMULATED OCPP 1.6J charger for developing and showing
// the Enebula platform without the physical Dove chargers. It connects to the
// gateway like a real charge point (HTTP Basic auth, subprotocol ocpp1.6),
// boots as vendor EnebulaSim with firmware sim-<version>, and plays charging
// sessions on command: RemoteStartTransaction, MeterValues with a monotonic
// energy register, RemoteStopTransaction, and the fault and drop scenarios.
//
//	DOVE_01_OCPP_PASSWORD=... ocpp-sim --url ws://127.0.0.1:9000/ocpp --id DOVE-01 \
//	    --connectors 1 --power-kw 7 --meter-interval 10s --scenario normal
//
// The password is read from the environment variable named by --password-env
// (default <ID>_OCPP_PASSWORD) and is never a flag, never logged. Every flag
// can also be set by an OCPP_SIM_<FLAG> variable; the flag wins. Logs are JSON,
// one line per protocol event, without idTags or payloads.
//
// Exit status: 0 after SIGINT/SIGTERM, 1 when the gateway refuses the charger
// (wrong password: no retry loop) or the run fails, 2 for a bad command line.
//
// Stopping the simulator only closes the WebSocket: a running transaction is
// not stopped (a simulated unplug is not a stop), so the gateway treats it as a
// disconnect.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/rs/zerolog"

	"github.com/enebula/charge/cmd/ocpp-sim/sim"
)

// version is set at build time (-ldflags "-X main.version=1.2.3").
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

// run is main without the process: it returns the exit status.
func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	opts, err := sim.ParseArgs(args, getenv, stderr)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return 0
	case err != nil:
		_, _ = fmt.Fprintln(stderr, "ocpp-sim:", err)
		return 2
	case opts.ShowVersion:
		_, _ = fmt.Fprintf(stdout, "ocpp-sim %s (simulated OCPP 1.6J charger, vendor %s, firmware sim-%s)\n", version, sim.Vendor, version)
		return 0
	}

	level, err := zerolog.ParseLevel(opts.LogLevel)
	if err != nil || level == zerolog.NoLevel {
		_, _ = fmt.Fprintf(stderr, "ocpp-sim: --log-level must be debug, info, warn or error (got %q)\n", opts.LogLevel)
		return 2
	}
	cfg := opts.Config
	cfg.Version = version
	cfg.Log = zerolog.New(stdout).Level(level).With().Timestamp().Logger()

	if err := sim.New(cfg).Run(ctx); err != nil {
		_, _ = fmt.Fprintln(stderr, "ocpp-sim:", scrub(err.Error(), cfg.Password))
		return 1
	}
	return 0
}

// scrub removes the password from a message (defence in depth: no error path
// puts it there).
func scrub(msg, secret string) string {
	if secret == "" {
		return msg
	}
	return strings.ReplaceAll(msg, secret, "[redacted]")
}
