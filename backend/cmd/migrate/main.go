// Command migrate applies the embedded database migrations.
//
//	migrate up       apply every pending migration
//	migrate down     roll back the most recent migration
//	migrate status   show the current version
//
// The database comes from DATABASE_URL in the environment only. For the dev
// database: set -a; . ../.env.local; set +a (from backend/).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/enebula/charge/migrations"
)

const usage = "usage: migrate up|down|status"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New(usage)
	}
	cmd := args[0]
	if cmd != "up" && cmd != "down" && cmd != "status" {
		return errors.New(usage)
	}
	url := getenv("DATABASE_URL")
	if url == "" {
		return errors.New("DATABASE_URL is not set")
	}
	cfg, err := pgx.ParseConfig(url) // errors from pgx redact the password
	if err != nil {
		return fmt.Errorf("invalid DATABASE_URL: %w", err)
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	p, err := migrations.NewProvider(db)
	if err != nil {
		return err
	}

	switch cmd {
	case "up":
		results, err := p.Up(ctx)
		if err != nil {
			return err
		}
		return report(ctx, p, out, fmt.Sprintf("applied %d migration(s);", len(results)))
	case "down":
		res, err := p.Down(ctx)
		if errors.Is(err, goose.ErrNoNextVersion) {
			return report(ctx, p, out, "nothing to roll back;")
		}
		if err != nil {
			return err
		}
		return report(ctx, p, out, fmt.Sprintf("rolled back %s;", res.Source.Path))
	default:
		return report(ctx, p, out, "status:")
	}
}

// report prints one line: what happened, the version and pending count.
func report(ctx context.Context, p *goose.Provider, out io.Writer, what string) error {
	statuses, err := p.Status(ctx)
	if err != nil {
		return err
	}
	pending := 0
	for _, s := range statuses {
		if s.State == goose.StatePending {
			pending++
		}
	}
	version, err := p.GetDBVersion(ctx)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "migrate: %s version %d, %d pending\n", what, version, pending)
	return err
}
