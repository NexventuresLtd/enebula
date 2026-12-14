package qr

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recorder counts every database call.
type recorder struct{ calls int }

func (r *recorder) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	r.calls++
	return pgconn.CommandTag{}, errors.New("recorder")
}
func (r *recorder) Query(context.Context, string, ...any) (pgx.Rows, error) {
	r.calls++
	return nil, errors.New("recorder")
}
func (r *recorder) QueryRow(context.Context, string, ...any) pgx.Row {
	r.calls++
	return errRow{}
}

type errRow struct{}

func (errRow) Scan(...any) error { return pgx.ErrNoRows }

func TestResolve_MalformedTokenNeverQueriesDB(t *testing.T) {
	ctx := context.Background()
	valid, _, err := newToken()
	require.NoError(t, err)
	require.Len(t, valid, 43)

	for name, tok := range map[string]string{
		"empty":              "",
		"short":              "abc",
		"42 chars":           valid[:42],
		"44 chars":           valid + "A",
		"padding":            valid[:42] + "=",
		"std alphabet +":     "+" + valid[1:],
		"std alphabet /":     "/" + valid[1:],
		"bang":               "!" + valid[1:],
		"space":              " " + valid[1:],
		"unicode":            "é" + valid[2:],
		"non-zero tail bits": strings.Repeat("A", 42) + "B",
		"sql":                "' OR 1=1 --" + strings.Repeat("A", 32),
		"percent wildcard":   strings.Repeat("%", 43),
	} {
		t.Run(name, func(t *testing.T) {
			rec := &recorder{}
			_, err := resolve(ctx, rec, tok)
			assert.ErrorIs(t, err, ErrNotFound)
			assert.Zero(t, rec.calls, "rejected without touching the database")
		})
	}

	rec := &recorder{}
	_, err = resolve(ctx, rec, valid)
	assert.ErrorIs(t, err, ErrNotFound, "well-formed but unknown")
	assert.Equal(t, 1, rec.calls, "a well-formed token is looked up once, by hash")
}

func TestNewToken(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		tok, hash, err := newToken()
		require.NoError(t, err)
		assert.Regexp(t, `^[A-Za-z0-9_-]{43}$`, tok)
		assert.Len(t, hash, 32)
		assert.Equal(t, hashToken(tok), hash)
		assert.True(t, wellFormed(tok))
		assert.False(t, seen[tok])
		seen[tok] = true
	}
}
