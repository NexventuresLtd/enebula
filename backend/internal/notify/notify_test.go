package notify_test

import (
	"context"
	"errors"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/mail"
	"github.com/enebula/charge/internal/notify"
)

type box struct {
	fail bool
	sent []mail.Message
}

func (b *box) Send(_ context.Context, m mail.Message) error {
	if b.fail {
		return errors.New("down")
	}
	b.sent = append(b.sent, m)
	return nil
}

func TestEachEventIsMailedOnceAndRetriedWhenSendingFails(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	_, err := pool.Exec(ctx, `
		WITH u AS (INSERT INTO users (phone, email, role, email_language) VALUES ('+250788000111', 'a@example.rw', 'customer', 'fr') RETURNING id)
		INSERT INTO payments (user_id, reference, provider, channel, amount, status, idempotency_key)
		SELECT id, 'EBC-ABCDE12345', 'simulator', 'mtn_momo', 7000, 'successful', 'k1' FROM u`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO notifications (kind, code, severity, message) VALUES ('alert', 'lost_contact', 'critical', 'DOVE-01 is silent')`)
	require.NoError(t, err)

	b := &box{fail: true}
	w := &notify.Worker{Pool: pool, Mail: b, BaseURL: "https://charge.example.rw", Ops: "ops@example.rw", Log: zerolog.Nop()}
	w.Pass(ctx)
	b.fail = false
	w.Pass(ctx)
	w.Pass(ctx)

	require.Len(t, b.sent, 2)
	assert.Equal(t, "a@example.rw", b.sent[0].To)
	assert.Contains(t, b.sent[0].Lines[0], "7000 RWF")
	assert.Equal(t, "https://charge.example.rw/wallet", b.sent[0].URL)
	assert.Equal(t, "ops@example.rw", b.sent[1].To)
	assert.Equal(t, "[critical] lost_contact", b.sent[1].Subject)
}
