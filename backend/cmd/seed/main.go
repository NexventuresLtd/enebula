// Command seed loads a station network from a JSON file (by default the Dove
// Hotel pilot, backend/seeds/dove.json) through the same services the admin
// API uses. It is idempotent: what already exists (matched by organization
// name, station name, charger identity and tariff target) is left unchanged,
// so a second run changes no row and generates no new password.
//
//	seed [--file path] [--env-file path]
//
// New chargers get a generated OCPP password. It is never printed: it is
// written to the env file (default <repo>/.env.local, mode 0600, other lines
// kept) as <IDENTITY>_OCPP_PASSWORD, e.g. DOVE_01_OCPP_PASSWORD. A station
// without coordinates is refused before anything is written; one marked
// "coordinates_are_placeholder" is loaded with a warning.
//
// The database comes from DATABASE_URL (set -a; . ../.env.local; set +a from
// backend/). It refuses to run with a production configuration.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/tariff"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "seed:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	root, rootErr := repoRoot()
	fs := flag.NewFlagSet("seed", flag.ContinueOnError)
	file := fs.String("file", filepath.Join(root, "backend", "seeds", "dove.json"), "seed file")
	envFile := fs.String("env-file", filepath.Join(root, ".env.local"), "where generated OCPP passwords are written")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if rootErr != nil && (!flagSet(fs, "file") || !flagSet(fs, "env-file")) {
		return fmt.Errorf("%w; pass --file and --env-file", rootErr)
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	if cfg.IsProduction() {
		return errors.New("refusing to seed with a production configuration (the seed creates simulated chargers)")
	}
	if cfg.DatabaseURL == "" {
		return errors.New("DATABASE_URL is not set")
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	return seed(ctx, pool, options{File: *file, EnvFile: *envFile, Out: os.Stdout, Clock: clock.Real})
}

func flagSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == name })
	return set
}

// repoRoot walks up from the working directory to the directory holding
// backend/go.mod.
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "backend", "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("cannot find the repository root (a directory with backend/go.mod)")
		}
		dir = parent
	}
}

type options struct {
	File, EnvFile string
	Out           io.Writer
	BcryptCost    int // 0: the service default (12)
	Clock         clock.Clock
}

type seedFile struct {
	Organization struct {
		Name      string                 `json:"name"`
		Kind      string                 `json:"kind"`
		City      string                 `json:"city"`
		Agreement *tariff.AgreementInput `json:"agreement"`
	} `json:"organization"`
	Tariff *struct {
		Name              string       `json:"name"`
		Scope             tariff.Scope `json:"scope"` // organization | station
		SellPerKWh        int64        `json:"sell_per_kwh"`
		VATBps            int32        `json:"vat_bps"`
		TaxInclusive      *bool        `json:"tax_inclusive"`
		MaxSessionMinutes int32        `json:"max_session_minutes"`
		MaxSessionWh      int64        `json:"max_session_wh"`
	} `json:"tariff"`
	Stations []seedStation `json:"stations"`
}

type seedStation struct {
	Name        string          `json:"name"`
	Address     string          `json:"address"`
	Description string          `json:"description"`
	Lat         *float64        `json:"lat"`
	Lng         *float64        `json:"lng"`
	Placeholder bool            `json:"coordinates_are_placeholder"`
	Hours       json.RawMessage `json:"opening_hours"`
	Amenities   []string        `json:"amenities"`
	Chargers    []seedCharger   `json:"chargers"`
}

type seedCharger struct {
	Identity    string                    `json:"identity"`
	Name        string                    `json:"name"`
	Protocol    string                    `json:"protocol"`
	IsSimulated bool                      `json:"is_simulated"`
	RatedKW     float64                   `json:"rated_kw"`
	Connectors  []stations.ConnectorInput `json:"connectors"`
}

// load reads and checks the whole file before anything is written.
func load(path string) (seedFile, error) {
	var f seedFile
	b, err := os.ReadFile(path)
	if err != nil {
		return f, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return f, fmt.Errorf("%s: %w", path, err)
	}
	if strings.TrimSpace(f.Organization.Name) == "" {
		return f, fmt.Errorf("%s: organization.name is required", path)
	}
	if f.Organization.Kind == "" {
		f.Organization.Kind = "partner"
	}
	if f.Tariff != nil && f.Tariff.Scope != tariff.ScopeOrganization && f.Tariff.Scope != tariff.ScopeStation {
		return f, fmt.Errorf("%s: tariff.scope must be organization or station", path)
	}
	for _, st := range f.Stations {
		if st.Lat == nil || st.Lng == nil {
			return f, fmt.Errorf("%s: station %q has no coordinates (lat and lng are required; "+
				"use approximate ones with \"coordinates_are_placeholder\": true if the real ones are unknown)", path, st.Name)
		}
	}
	return f, nil
}

// envKey names the env variable holding a charger's OCPP password:
// DOVE-01 -> DOVE_01_OCPP_PASSWORD.
func envKey(identity string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(identity) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String() + "_OCPP_PASSWORD"
}

func seed(ctx context.Context, pool *pgxpool.Pool, o options) error {
	f, err := load(o.File)
	if err != nil {
		return err
	}
	out := o.Out
	if out == nil {
		out = io.Discard
	}
	net, err := stations.NewService(stations.Options{Pool: pool, Clock: o.Clock, BcryptCost: o.BcryptCost})
	if err != nil {
		return err
	}
	prices, err := tariff.NewService(tariff.Options{Pool: pool, Clock: o.Clock})
	if err != nil {
		return err
	}
	all := stations.ScopeAll()

	// Organization (and its first agreement).
	org, err := net.FindOrganizationByName(ctx, all, f.Organization.Name)
	switch {
	case errors.Is(err, stations.ErrNotFound):
		org, err = net.CreateOrganization(ctx, stations.OrganizationInput{
			Name: f.Organization.Name, Kind: f.Organization.Kind, City: f.Organization.City,
			Agreement: f.Organization.Agreement,
		}, nil)
		if err != nil {
			return fmt.Errorf("organization %q: %w", f.Organization.Name, err)
		}
		fmt.Fprintf(out, "created organization %q\n", org.Name)
	case err != nil:
		return err
	default:
		fmt.Fprintf(out, "organization %q exists; left unchanged\n", org.Name)
		if f.Organization.Agreement != nil {
			list, err := prices.ListAgreements(ctx, org.ID)
			if err != nil {
				return err
			}
			if len(list) == 0 {
				if _, err := prices.AddAgreement(ctx, org.ID, *f.Organization.Agreement); err != nil {
					return fmt.Errorf("agreement: %w", err)
				}
				fmt.Fprintln(out, "  added its partner agreement")
			}
		}
	}

	var written []string // charger identities whose password went to the env file
	var tariffTargets []uuid.UUID
	if f.Tariff != nil && f.Tariff.Scope == tariff.ScopeOrganization {
		tariffTargets = append(tariffTargets, org.ID)
	}

	for _, sf := range f.Stations {
		if sf.Placeholder {
			fmt.Fprintf(out, "WARNING: station %q uses placeholder coordinates (%v, %v). They are NOT its real "+
				"location; replace them with the surveyed GPS position before customers rely on the map.\n",
				sf.Name, *sf.Lat, *sf.Lng)
		}
		st, err := net.FindStationByName(ctx, all, org.ID, sf.Name)
		switch {
		case errors.Is(err, stations.ErrNotFound):
			amenities := sf.Amenities
			if amenities == nil {
				amenities = []string{}
			}
			st, err = net.CreateStation(ctx, all, stations.StationInput{
				OrganizationID: org.ID, Name: sf.Name, Address: sf.Address, Description: sf.Description,
				Lat: sf.Lat, Lng: sf.Lng, OpeningHours: sf.Hours, Amenities: amenities,
			})
			if err != nil {
				return fmt.Errorf("station %q: %w", sf.Name, err)
			}
			fmt.Fprintf(out, "created station %q\n", st.Name)
		case err != nil:
			return err
		default:
			fmt.Fprintf(out, "station %q exists; left unchanged\n", st.Name)
		}
		if f.Tariff != nil && f.Tariff.Scope == tariff.ScopeStation {
			tariffTargets = append(tariffTargets, st.ID)
		}

		for _, cf := range sf.Chargers {
			ch, err := net.FindChargerByIdentity(ctx, all, cf.Identity)
			if err == nil {
				fmt.Fprintf(out, "charger %s exists; left unchanged (its OCPP password is not regenerated)\n", ch.Identity)
				continue
			}
			if !errors.Is(err, stations.ErrNotFound) {
				return err
			}
			ch, password, err := net.CreateCharger(ctx, all, stations.ChargerInput{
				StationID: st.ID, Identity: cf.Identity, Name: cf.Name, Protocol: cf.Protocol,
				IsSimulated: cf.IsSimulated, RatedKW: cf.RatedKW, Connectors: cf.Connectors,
			})
			if err != nil {
				return fmt.Errorf("charger %s: %w", cf.Identity, err)
			}
			// Written at once, so a later failure cannot lose the password.
			if err := upsertEnv(o.EnvFile, map[string]string{envKey(ch.Identity): password}); err != nil {
				return fmt.Errorf("charger %s was created but its OCPP password could not be saved (rotate it "+
					"with POST /api/v1/admin/chargers/%s/credentials/rotate): %w", ch.Identity, ch.ID, err)
			}
			written = append(written, ch.Identity)
			fmt.Fprintf(out, "created charger %s with %d connector(s)\n", ch.Identity, len(ch.Connectors))
		}
	}

	// Default tariff: one version from now, if the target has no tariff yet.
	if f.Tariff != nil {
		for _, target := range tariffTargets {
			if err := seedTariff(ctx, prices, f, target, out); err != nil {
				return err
			}
		}
	}

	if len(written) > 0 {
		keys := make([]string, len(written))
		for i, id := range written {
			keys[i] = envKey(id)
		}
		fmt.Fprintf(out, "OCPP passwords for %s were written to %s as %s (mode 0600). They are not shown here "+
			"and cannot be read back; rotate a charger's credentials to get a new one.\n",
			strings.Join(written, ", "), o.EnvFile, strings.Join(keys, ", "))
	}
	return nil
}

func seedTariff(ctx context.Context, prices *tariff.Service, f seedFile, target uuid.UUID, out io.Writer) error {
	t := f.Tariff
	tf, err := prices.FindTariff(ctx, t.Scope, target)
	switch {
	case errors.Is(err, tariff.ErrNotFound):
		tf, err = prices.CreateTariff(ctx, tariff.TariffInput{Name: t.Name, Scope: t.Scope, TargetID: target})
		if err != nil {
			return fmt.Errorf("tariff: %w", err)
		}
		fmt.Fprintf(out, "created %s tariff %q\n", t.Scope, tf.Name)
	case err != nil:
		return err
	default:
		full, err := prices.GetTariff(ctx, tf.ID)
		if err != nil {
			return err
		}
		if len(full.Versions) > 0 {
			fmt.Fprintf(out, "%s tariff %q exists; left unchanged\n", t.Scope, tf.Name)
			return nil
		}
	}
	v, err := prices.AddVersion(ctx, tf.ID, tariff.VersionInput{
		SellPerKWh: t.SellPerKWh, VATBps: t.VATBps, TaxInclusive: t.TaxInclusive,
		MaxSessionMinutes: t.MaxSessionMinutes, MaxSessionWh: t.MaxSessionWh,
	})
	if err != nil {
		return fmt.Errorf("tariff version: %w", err)
	}
	fmt.Fprintf(out, "  version: %d RWF/kWh, VAT %d bps, from %s\n", v.SellPerKWh, v.VATBps, v.ValidFrom.Format("2006-01-02 15:04 MST"))
	return nil
}
