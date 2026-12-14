package qr_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rscqr "rsc.io/qr"

	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/qr"
	"github.com/enebula/charge/internal/tariff"
)

func TestQRURL(t *testing.T) {
	assert.Equal(t, "https://charge.enebula.rw/c/abc_-9", qr.QRURL("https://charge.enebula.rw", "abc_-9"))
	assert.Equal(t, "https://charge.enebula.rw/c/abc", qr.QRURL("https://charge.enebula.rw/", "abc"))
	assert.Equal(t, "http://localhost:5173/c/x", qr.QRURL("http://localhost:5173//", "x"))
}

func TestQR_TokenContainsNoUUID(t *testing.T) {
	a := newAPI(t)
	s := a.site("NoUUID")
	cn := s.charger.Connectors[0]
	for _, target := range []qr.Target{{Kind: qr.KindConnector, ID: cn.ID}, {Kind: qr.KindStation, ID: s.station.ID}} {
		tok, err := a.qr.Issue(a.ctx, target.Kind, target.ID)
		require.NoError(t, err)
		assert.Len(t, tok, 43)
		assert.Regexp(t, `^[A-Za-z0-9_-]{43}$`, tok)
		for _, id := range []uuid.UUID{cn.ID, s.station.ID, s.charger.ID, s.org.ID} {
			hex := strings.ReplaceAll(id.String(), "-", "")
			for _, part := range []string{id.String(), hex, strings.ToUpper(hex), hex[:12], hex[20:]} {
				assert.NotContains(t, strings.ToLower(tok), strings.ToLower(part))
			}
		}
		got, err := a.qr.Resolve(a.ctx, tok)
		require.NoError(t, err)
		assert.Equal(t, target, got)

		var stored []byte
		require.NoError(t, a.pool.QueryRow(a.ctx, `SELECT token_hash FROM qr_tokens WHERE revoked_at IS NULL
			AND coalesce(station_id, connector_id) = $1`, target.ID).Scan(&stored))
		assert.Len(t, stored, 32, "only the SHA-256 is stored")
		assert.NotContains(t, string(stored), tok)
	}

	_, err := a.qr.Issue(a.ctx, qr.KindConnector, cn.ID)
	assert.ErrorIs(t, err, qr.ErrConflict, "one live token per target: use Regenerate")
	_, err = a.qr.Issue(a.ctx, qr.KindConnector, uuid.New())
	assert.ErrorIs(t, err, qr.ErrNotFound, "unknown target")
	_, err = a.qr.Issue(a.ctx, qr.Kind("charger"), cn.ID)
	assert.Error(t, err)
}

// stripRequestID removes the request id, the one part of an error body that
// differs between two requests.
func stripRequestID(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))
	e, ok := body["error"].(map[string]any)
	require.True(t, ok, "%s", raw)
	delete(e, "request_id")
	return body
}

func TestQR_UnknownAndRevokedIdentical(t *testing.T) {
	a := newAPI(t)
	s := a.site("Identical")
	old, err := a.qr.Regenerate(a.ctx, qr.KindConnector, s.charger.Connectors[0].ID)
	require.NoError(t, err)
	_, err = a.qr.Regenerate(a.ctx, qr.KindConnector, s.charger.Connectors[0].ID)
	require.NoError(t, err)
	unknown := strings.Repeat("A", 43)

	_, err = a.qr.Resolve(a.ctx, old)
	assert.ErrorIs(t, err, qr.ErrNotFound, "revoked")
	_, err = a.qr.Resolve(a.ctx, unknown)
	assert.ErrorIs(t, err, qr.ErrNotFound, "unknown")
	_, err = a.qr.Resolve(a.ctx, "short")
	assert.ErrorIs(t, err, qr.ErrNotFound, "malformed")

	revoked := a.do(http.MethodGet, "/api/v1/qr/"+old, "")
	require.Equal(t, http.StatusNotFound, revoked.status)
	want := stripRequestID(t, revoked.raw)
	assert.Equal(t, "not_found", revoked.code())
	for name, tok := range map[string]string{
		"unknown": unknown, "malformed": "short", "too long": unknown + "AAAA", "bad charset": strings.Repeat("~", 43),
	} {
		r := a.do(http.MethodGet, "/api/v1/qr/"+tok, "")
		assert.Equal(t, http.StatusNotFound, r.status, name)
		assert.Equal(t, want, stripRequestID(t, r.raw), name)
		assert.Equal(t, revoked.header.Get("Content-Type"), r.header.Get("Content-Type"), name)
	}
}

func TestQR_RegenerateRevokesOld(t *testing.T) {
	a := newAPI(t)
	s := a.site("Regen")
	cn := s.charger.Connectors[0]
	admin := a.admin()
	path := "/api/v1/admin/connectors/" + cn.ID.String() + "/qr?format=json"

	first := a.do(http.MethodPost, path, admin)
	require.Equal(t, http.StatusOK, first.status, "%s", first.raw)
	assert.Equal(t, "no-store", first.header.Get("Cache-Control"))
	tok1 := first.data()["token"].(string)
	assert.Equal(t, qr.QRURL(publicBase, tok1), first.data()["url"])
	assert.Equal(t, http.StatusOK, a.do(http.MethodGet, "/api/v1/qr/"+tok1, "").status)

	second := a.do(http.MethodPost, path, admin)
	require.Equal(t, http.StatusOK, second.status)
	tok2 := second.data()["token"].(string)
	assert.NotEqual(t, tok1, tok2)

	assert.Equal(t, http.StatusNotFound, a.do(http.MethodGet, "/api/v1/qr/"+tok1, "").status, "the old sticker stops working")
	assert.Equal(t, http.StatusOK, a.do(http.MethodGet, "/api/v1/qr/"+tok2, "").status)

	var live, total int
	require.NoError(t, a.pool.QueryRow(a.ctx, `SELECT count(*) FILTER (WHERE revoked_at IS NULL), count(*)
		FROM qr_tokens WHERE connector_id = $1`, cn.ID).Scan(&live, &total))
	assert.Equal(t, 1, live)
	assert.Equal(t, 2, total)

	// Audited, never with the token in it.
	rows, err := a.pool.Query(a.ctx, `SELECT action, target, detail::text, actor_id IS NOT NULL FROM audit_logs ORDER BY id`)
	require.NoError(t, err)
	n := 0
	for rows.Next() {
		var action, target, detail string
		var hasActor bool
		require.NoError(t, rows.Scan(&action, &target, &detail, &hasActor))
		n++
		assert.Equal(t, "qr.issue", action)
		assert.Equal(t, "connector:"+cn.ID.String(), target)
		assert.True(t, hasActor)
		for _, tok := range []string{tok1, tok2} {
			assert.NotContains(t, detail, tok)
			assert.NotContains(t, detail, tok[:16])
		}
		assert.NotContains(t, strings.ToLower(detail), "token")
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, 2, n)
}

func TestSticker_IsPNG(t *testing.T) {
	a := newAPI(t)
	s := a.site("Sticker")
	admin := a.admin()

	for _, path := range []string{
		"/api/v1/admin/stations/" + s.station.ID.String() + "/qr",
		"/api/v1/admin/connectors/" + s.charger.Connectors[1].ID.String() + "/qr?format=png",
	} {
		r := a.do(http.MethodPost, path, admin)
		require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
		assert.Equal(t, "image/png", r.header.Get("Content-Type"))
		assert.Equal(t, "no-store", r.header.Get("Cache-Control"))
		require.NotEmpty(t, r.raw)

		img, format, err := image.Decode(bytes.NewReader(r.raw))
		require.NoError(t, err)
		assert.Equal(t, "png", format)
		b := img.Bounds()
		assert.Equal(t, b.Dx(), b.Dy(), "square")
		assert.Zero(t, b.Dx()%qr.StickerScale, "whole modules")
		modules := b.Dx() / qr.StickerScale
		assert.GreaterOrEqual(t, modules, 21+2*qr.StickerQuietZone, "at least a version-1 code plus its quiet zone")

		var black, white int
		for y := b.Min.Y; y < b.Max.Y; y += qr.StickerScale {
			for x := b.Min.X; x < b.Max.X; x += qr.StickerScale {
				if color.GrayModel.Convert(img.At(x, y)).(color.Gray).Y < 128 {
					black++
				} else {
					white++
				}
			}
		}
		assert.Positive(t, black, "not blank")
		assert.Positive(t, white)
		// The quiet zone is white.
		assert.Equal(t, uint8(255), color.GrayModel.Convert(img.At(0, 0)).(color.Gray).Y)
	}

	// The package function draws exactly the code's modules, for a fixed URL.
	url := "https://charge.enebula.rw/c/" + strings.Repeat("A", 43)
	raw, err := qr.Sticker(url)
	require.NoError(t, err)
	img, err := png.Decode(bytes.NewReader(raw))
	require.NoError(t, err)
	code, err := rscqr.Encode(url, rscqr.M)
	require.NoError(t, err)
	side := (code.Size + 2*qr.StickerQuietZone) * qr.StickerScale
	require.Equal(t, image.Rect(0, 0, side, side), img.Bounds())
	isBlack := func(x, y int) bool { return color.GrayModel.Convert(img.At(x, y)).(color.Gray).Y < 128 }
	for my := -qr.StickerQuietZone; my < code.Size+qr.StickerQuietZone; my++ {
		for mx := -qr.StickerQuietZone; mx < code.Size+qr.StickerQuietZone; mx++ {
			want := code.Black(mx, my) // false in the quiet zone
			for _, off := range [][2]int{{0, 0}, {qr.StickerScale - 1, qr.StickerScale - 1}, {qr.StickerScale / 2, qr.StickerScale / 2}} {
				x := (mx+qr.StickerQuietZone)*qr.StickerScale + off[0]
				y := (my+qr.StickerQuietZone)*qr.StickerScale + off[1]
				require.Equal(t, want, isBlack(x, y), "module (%d,%d)", mx, my)
			}
		}
	}
	// Top-left finder pattern: dark corner, light ring, dark centre.
	assert.True(t, code.Black(0, 0) && !code.Black(1, 1) && code.Black(3, 3))
}

func TestQR_IssueRequiresStationsWrite(t *testing.T) {
	a := newAPI(t)
	s := a.site("Perms")
	path := "/api/v1/admin/stations/" + s.station.ID.String() + "/qr?format=json"

	r := a.do(http.MethodPost, path, "")
	assert.Equal(t, http.StatusUnauthorized, r.status)
	for _, role := range []identity.Role{
		identity.RolePartnerAdmin, identity.RolePartnerStaff, identity.RoleStationManager,
		identity.RoleCustomer, identity.RoleSupportAgent,
	} {
		r := a.do(http.MethodPost, path, a.user(role, &s.org.ID))
		assert.Equal(t, http.StatusForbidden, r.status, role)
	}
	ops := a.user(identity.RoleOperationsManager, nil)
	assert.Equal(t, http.StatusOK, a.do(http.MethodPost, path, ops).status)

	// Unknown and malformed targets are 404 and issue nothing.
	for _, p := range []string{
		"/api/v1/admin/stations/" + uuid.NewString() + "/qr",
		"/api/v1/admin/connectors/" + uuid.NewString() + "/qr",
		"/api/v1/admin/connectors/" + s.station.ID.String() + "/qr", // a station id is not a connector
		"/api/v1/admin/stations/not-a-uuid/qr",
	} {
		r := a.do(http.MethodPost, p, ops)
		assert.Equal(t, http.StatusNotFound, r.status, p)
		assert.Equal(t, "not_found", r.code(), p)
	}

	// A bad format is refused before anything is revoked.
	var before int
	require.NoError(t, a.pool.QueryRow(a.ctx, `SELECT count(*) FROM qr_tokens`).Scan(&before))
	r = a.do(http.MethodPost, "/api/v1/admin/stations/"+s.station.ID.String()+"/qr?format=svg", ops)
	assert.Equal(t, http.StatusBadRequest, r.status)
	var after int
	require.NoError(t, a.pool.QueryRow(a.ctx, `SELECT count(*) FROM qr_tokens`).Scan(&after))
	assert.Equal(t, before, after)

	// No GET hands out a token.
	assert.NotEqual(t, http.StatusOK, a.do(http.MethodGet, "/api/v1/admin/stations/"+s.station.ID.String()+"/qr", ops).status)
}

// forbiddenKeys may never appear as (part of) a key in public payloads.
var forbiddenKeys = []string{"ocpp", "password", "hash", "token", "identity", "credential", "secret"}

func assertNoSecrets(t *testing.T, v any, path string) {
	t.Helper()
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			for _, bad := range forbiddenKeys {
				assert.NotContains(t, strings.ToLower(k), bad, "key %s.%s", path, k)
			}
			assertNoSecrets(t, child, path+"."+k)
		}
	case []any:
		for i, child := range x {
			assertNoSecrets(t, child, fmt.Sprintf("%s[%d]", path, i))
		}
	}
}

func TestQR_ResolvePayloads(t *testing.T) {
	a := newAPI(t)
	s := a.site("Payload")
	cn := s.charger.Connectors[1]
	_, err := a.pool.Exec(a.ctx, `UPDATE chargers SET connected = true, last_seen_at = now() WHERE id = $1`, s.charger.ID)
	require.NoError(t, err)
	_, err = a.pool.Exec(a.ctx, `UPDATE connectors SET ocpp_status = 'Available' WHERE charger_id = $1`, s.charger.ID)
	require.NoError(t, err)
	tf, err := a.tf.CreateTariff(a.ctx, tariff.TariffInput{Name: "T", Scope: tariff.ScopeStation, TargetID: s.station.ID})
	require.NoError(t, err)
	_, err = a.tf.AddVersion(a.ctx, tf.ID, tariff.VersionInput{SellPerKWh: 350, VATBps: 1800, MaxSessionMinutes: 240, MaxSessionWh: 100_000})
	require.NoError(t, err)

	ctok, err := a.qr.Issue(a.ctx, qr.KindConnector, cn.ID)
	require.NoError(t, err)
	stok, err := a.qr.Issue(a.ctx, qr.KindStation, s.station.ID)
	require.NoError(t, err)

	r := a.do(http.MethodGet, "/api/v1/qr/"+ctok, "")
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	d := r.data()
	assert.Equal(t, "connector", d["kind"])
	conn := d["connector"].(map[string]any)
	assert.Equal(t, cn.ID.String(), conn["id"])
	assert.Equal(t, "available", conn["status"])
	assert.EqualValues(t, 350, conn["price_per_kwh"])
	assert.Equal(t, true, conn["simulated"])
	assert.Equal(t, s.station.ID.String(), d["station"].(map[string]any)["id"])
	assertNoSecrets(t, r.body, "connector-token")
	assert.NotContains(t, string(r.raw), s.charger.Identity)
	assert.NotContains(t, string(r.raw), ctok)

	r = a.do(http.MethodGet, "/api/v1/qr/"+stok, "")
	require.Equal(t, http.StatusOK, r.status)
	d = r.data()
	assert.Equal(t, "station", d["kind"])
	_, hasConnector := d["connector"]
	assert.False(t, hasConnector)
	st := d["station"].(map[string]any)
	assert.Equal(t, s.station.ID.String(), st["id"])
	assert.Len(t, st["connectors"], 2)
	assert.EqualValues(t, 2, st["available_connectors"])
	assertNoSecrets(t, r.body, "station-token")

	// A disabled station answers the same 404 as an unknown token.
	off := false
	_, err = a.pool.Exec(a.ctx, `UPDATE stations SET enabled = $2 WHERE id = $1`, s.station.ID, off)
	require.NoError(t, err)
	unknown := a.do(http.MethodGet, "/api/v1/qr/"+strings.Repeat("A", 43), "")
	for _, tok := range []string{ctok, stok} {
		r := a.do(http.MethodGet, "/api/v1/qr/"+tok, "")
		assert.Equal(t, http.StatusNotFound, r.status)
		assert.Equal(t, stripRequestID(t, unknown.raw), stripRequestID(t, r.raw))
	}
}

func TestQR_ResolveRateLimited(t *testing.T) {
	a := newAPI(t)
	tok := strings.Repeat("A", 43)
	for i := 1; i <= 30; i++ {
		r := a.do(http.MethodGet, "/api/v1/qr/"+tok, "")
		require.Equal(t, http.StatusNotFound, r.status, "request %d is within the limit", i)
	}
	r := a.do(http.MethodGet, "/api/v1/qr/"+tok, "")
	assert.Equal(t, http.StatusTooManyRequests, r.status, "the 31st in the window")
	assert.Equal(t, "rate_limited", r.code())
	assert.NotEmpty(t, r.header.Get("Retry-After"))

	// Another address has its own budget: a real listener sees 127.0.0.1,
	// where app.Test's requests come from 0.0.0.0.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = a.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = a.app.Shutdown() })
	client := &http.Client{Timeout: 10 * time.Second}
	var res *http.Response
	require.Eventually(t, func() bool {
		res, err = client.Get("http://" + ln.Addr().String() + "/api/v1/qr/" + tok)
		return err == nil
	}, 5*time.Second, 50*time.Millisecond)
	other := a.read(res)
	assert.Equal(t, http.StatusNotFound, other.status, "a different IP is unaffected")
}
