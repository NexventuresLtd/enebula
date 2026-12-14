// Package migrations holds the database schema: goose SQL migrations embedded
// from this directory plus the Go migration 0002_spatial.go.
package migrations

import (
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"io/fs"
	"slices"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// embedded holds every migration source. 0002_spatial.go is embedded too so
// that goose sees its version on the filesystem and Hash covers its contents.
//
//go:embed *.sql 0002_spatial.go
var embedded embed.FS

// FS returns the embedded migration sources.
func FS() embed.FS { return embedded }

// NewProvider returns a goose provider for db with the embedded migrations.
// Concurrent runs against the same database are serialised by an advisory lock.
func NewProvider(db *sql.DB) (*goose.Provider, error) {
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return nil, err
	}
	return goose.NewProvider(goose.DialectPostgres, db, embedded, goose.WithSessionLocker(locker))
}

// Hash identifies the migration set: SHA-256 over every embedded file name and
// its contents, in name order. Test templates are keyed by it.
func Hash() string {
	entries, err := fs.ReadDir(embedded, ".")
	if err != nil {
		panic("migrations: reading embedded files: " + err.Error())
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	h := sha256.New()
	for _, name := range names {
		b, err := embedded.ReadFile(name)
		if err != nil {
			panic("migrations: reading " + name + ": " + err.Error())
		}
		h.Write([]byte(name))
		h.Write([]byte{0})
		h.Write(b)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
