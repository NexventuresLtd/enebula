// Package notify e-mails what has happened: a top-up that arrived, a charging
// receipt, a new staff account, a password reset by an administrator and the
// operational alerts. It reads the database on a timer, so no payment or
// charging path ever waits for a mail server.
package notify

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"

	"github.com/enebula/charge/internal/mail"
)

const (
	every = 30 * time.Second
	batch = 50
)

// Worker sends the notification e-mails.
type Worker struct {
	Pool    *pgxpool.Pool
	Mail    mail.Sender
	BaseURL string // the web app, for links
	Ops     string // where alerts go ("" sends none)
	Log     zerolog.Logger
}

// event is one e-mail owed: kind and ref identify it, so it is sent once.
type event struct {
	ref, to, lang string
	args          []any
}

type source struct {
	kind, path string
	// query returns ref, address, language and then the values of the text,
	// for events of the last day that have no e-mail yet ($1 is the kind).
	query string
}

var sources = []source{
	{"topup", "/wallet", `
		SELECT p.id::text, u.email::text, u.email_language, p.amount, p.reference
		FROM payments p JOIN users u ON u.id = p.user_id
		WHERE p.status = 'successful' AND p.status_changed_at > now() - interval '24 hours' AND u.email IS NOT NULL`},
	{"receipt", "/receipts/", `
		SELECT r.id::text, u.email::text, u.email_language, r.station_name, r.total_rwf,
		       to_char(r.energy_wh / 1000.0, 'FM999999990.00'), r.number
		FROM receipts r JOIN users u ON u.id = r.user_id
		WHERE r.issued_at > now() - interval '24 hours' AND u.email IS NOT NULL`},
	{"welcome", "/staff/signin", `
		SELECT u.id::text, u.email::text, u.email_language
		FROM users u
		WHERE u.role <> 'customer' AND u.must_change_password AND u.email IS NOT NULL
		  AND u.created_at > now() - interval '24 hours'`},
	{"admin_reset", "", `
		SELECT a.id::text, u.email::text, u.email_language
		FROM audit_logs a JOIN users u ON a.target = 'user:' || u.id
		WHERE a.action IN ('user.password_reset', 'customer.password_reset')
		  AND a.created_at > now() - interval '24 hours' AND u.email IS NOT NULL`},
}

const alertQuery = `
	SELECT n.id::text, '' AS to, 'en' AS lang, n.severity, n.code, n.message
	FROM notifications n
	WHERE n.kind = 'alert' AND n.severity IN ('warning', 'critical') AND n.resolved_at IS NULL
	  AND n.created_at > now() - interval '24 hours'`

type text struct {
	subject, line, button string
}

// Placeholders are filled with the values of the source query, in order.
var texts = map[string]map[string]text{
	"topup": {
		"en": {"Money added to your wallet", "RWF %v arrived in your wallet (reference %v).", "Open my wallet"},
		"fr": {"Votre portefeuille a été rechargé", "%v RWF sont arrivés dans votre portefeuille (référence %v).", "Ouvrir mon portefeuille"},
		"rw": {"Amafaranga yageze mu ikofi yawe", "RWF %v yageze mu ikofi yawe (nimero %v).", "Fungura ikofi yanjye"},
	},
	"receipt": {
		"en": {"Your charging receipt", "Charging at %v is finished. You paid RWF %v for %v kWh (receipt %v).", "View receipt"},
		"fr": {"Votre reçu de recharge", "La recharge à %v est terminée. Vous avez payé %v RWF pour %v kWh (reçu %v).", "Voir le reçu"},
		"rw": {"Inyemezabwishyu yawe", "Gusharija kuri %v byarangiye. Wishyuye RWF %v kuri kWh %v (inyemezabwishyu %v).", "Reba inyemezabwishyu"},
	},
	"welcome": {
		"en": {"Your Enebula Charge account", "An account was created for you. Sign in with this e-mail address and the temporary password your administrator gives you; you will then choose your own.", "Sign in"},
	},
	"admin_reset": {
		"en": {"Your password was reset", "An administrator reset the password of your account. If you did not ask for this, contact info@enebularw.com.", "Open Enebula Charge"},
		"fr": {"Votre mot de passe a été réinitialisé", "Un administrateur a réinitialisé le mot de passe de votre compte. Si vous ne l'avez pas demandé, contactez info@enebularw.com.", "Ouvrir Enebula Charge"},
		"rw": {"Ijambobanga ryawe ryahinduwe", "Umuyobozi yahinduye ijambobanga rya konti yawe. Niba utabisabye, andikira info@enebularw.com.", "Fungura Enebula Charge"},
	},
}

// Run sends until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		w.Pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Pass sends everything owed now.
func (w *Worker) Pass(ctx context.Context) {
	for _, src := range sources {
		w.send(ctx, src.kind, src.query, func(e event) mail.Message {
			tx := texts[src.kind][mail.Lang(e.lang)]
			if tx.subject == "" {
				tx = texts[src.kind]["en"]
			}
			path := src.path
			if src.kind == "receipt" {
				path += e.ref
			}
			return mail.Message{To: e.to, Subject: tx.subject, Heading: tx.subject,
				Lines: []string{fmt.Sprintf(tx.line, e.args...)}, Button: tx.button, URL: strings.TrimRight(w.BaseURL, "/") + path}
		})
	}
	if w.Ops == "" {
		return
	}
	w.send(ctx, "alert", alertQuery, func(e event) mail.Message {
		subject := fmt.Sprintf("[%v] %v", e.args[0], e.args[1])
		return mail.Message{To: w.Ops, Subject: subject, Heading: subject, Lines: []string{fmt.Sprint(e.args[2])},
			Button: "Open the alerts", URL: strings.TrimRight(w.BaseURL, "/") + "/admin/alerts"}
	})
}

func (w *Worker) send(ctx context.Context, kind, query string, build func(event) mail.Message) {
	rows, err := w.Pool.Query(ctx, `SELECT * FROM (`+query+`) AS q(ref) WHERE NOT EXISTS (
		SELECT 1 FROM email_notifications s WHERE s.kind = $1 AND s.ref = q.ref) LIMIT $2`, kind, batch)
	if err != nil {
		w.fail(ctx, kind, err)
		return
	}
	events, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (event, error) {
		v, err := r.Values()
		if err != nil {
			return event{}, err
		}
		str := func(i int) string { s, _ := v[i].(string); return s }
		return event{ref: str(0), to: str(1), lang: str(2), args: v[3:]}, nil
	})
	if err != nil {
		w.fail(ctx, kind, err)
		return
	}
	for _, e := range events {
		// Claimed first, so two processes never send the same e-mail.
		tag, err := w.Pool.Exec(ctx, `INSERT INTO email_notifications (kind, ref) VALUES ($1, $2) ON CONFLICT DO NOTHING`, kind, e.ref)
		if err != nil || tag.RowsAffected() == 0 {
			if err != nil {
				w.fail(ctx, kind, err)
			}
			continue
		}
		if err := w.Mail.Send(ctx, build(e)); err != nil {
			w.fail(ctx, kind, err)
			// Give the claim back: it is tried again on the next pass.
			_, _ = w.Pool.Exec(context.WithoutCancel(ctx), `DELETE FROM email_notifications WHERE kind = $1 AND ref = $2`, kind, e.ref)
			return
		}
	}
}

func (w *Worker) fail(ctx context.Context, kind string, err error) {
	if ctx.Err() == nil {
		w.Log.Warn().Err(err).Str("kind", kind).Msg("notify: e-mail not sent")
	}
}
