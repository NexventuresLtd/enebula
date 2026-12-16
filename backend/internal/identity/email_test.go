package identity_test

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/mail"
)

type fakeMail struct {
	mu   sync.Mutex
	msgs []mail.Message
}

func (f *fakeMail) Send(_ context.Context, m mail.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, m)
	return nil
}

func (f *fakeMail) lastCode(t *testing.T, h *harness, to string) string {
	t.Helper()
	h.svc.WaitMail()
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.msgs) - 1; i >= 0; i-- {
		if f.msgs[i].To == to && f.msgs[i].Code != "" {
			return f.msgs[i].Code
		}
	}
	t.Fatalf("no code mailed to %s", to)
	return ""
}

func TestEmailLinkSignInAndReset(t *testing.T) {
	box := &fakeMail{}
	h := newHarness(t, devCfg(), func(o *identity.Options) { o.Mail = box })
	const addr = "driver@example.rw"

	reg := h.register(pwPhone, pwGood)
	require.Equal(t, http.StatusOK, reg.status)
	token, _ := reg.data()["access_token"].(string)

	// Nobody has this address yet: the same answer, and nothing is sent.
	r := h.do(http.MethodPost, "/api/v1/auth/password/forgot", map[string]string{"email": addr})
	require.Equal(t, http.StatusOK, r.status)
	h.svc.WaitMail()
	assert.Empty(t, box.msgs)

	r = h.do(http.MethodPost, "/api/v1/auth/email/link", map[string]string{"email": " Driver@Example.rw "}, withBearer(token))
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.NotContains(t, r.data(), "dev_code")
	code := box.lastCode(t, h, addr)
	r = h.do(http.MethodPost, "/api/v1/auth/email/link/confirm", map[string]string{"email": addr, "code": code}, withBearer(token))
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)

	require.Equal(t, http.StatusOK, h.do(http.MethodPost, "/api/v1/auth/email/request", map[string]string{"email": addr}).status)
	code = box.lastCode(t, h, addr)
	wrong := "000000"
	if code == wrong {
		wrong = "000001"
	}
	r = h.do(http.MethodPost, "/api/v1/auth/email/verify", map[string]string{"email": addr, "code": wrong})
	assert.Equal(t, "otp_invalid", r.errCode())
	r = h.do(http.MethodPost, "/api/v1/auth/email/verify", map[string]string{"email": addr, "code": code})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	r = h.do(http.MethodPost, "/api/v1/auth/email/verify", map[string]string{"email": addr, "code": code})
	assert.Equal(t, "otp_invalid", r.errCode(), "a code works once")

	require.Equal(t, http.StatusOK, h.do(http.MethodPost, "/api/v1/auth/password/forgot", map[string]string{"email": addr}).status)
	code = box.lastCode(t, h, addr)
	// A refused password leaves the code usable.
	r = h.do(http.MethodPost, "/api/v1/auth/password/reset", map[string]string{"email": addr, "code": code, "new_password": "short"})
	assert.Equal(t, "password_too_short", r.errCode())
	r = h.do(http.MethodPost, "/api/v1/auth/password/reset", map[string]string{"email": addr, "code": code, "new_password": pwChanged})
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.Equal(t, http.StatusOK, h.login(pwPhone, pwChanged).status)
	assert.Equal(t, http.StatusUnauthorized, h.login(pwPhone, pwGood).status)
	assert.Equal(t, http.StatusUnauthorized, h.do(http.MethodGet, "/api/v1/auth/me", nil, withBearer(token)).status, "old sessions end")
}

func TestEmailCodeLocksAfterWrongGuesses(t *testing.T) {
	box := &fakeMail{}
	h := newHarness(t, devCfg(), func(o *identity.Options) { o.Mail = box })
	h.addStaff("ops@example.rw", pwGood, "super_admin", 4)

	// Sign-in by code is for customers only.
	require.Equal(t, http.StatusOK, h.do(http.MethodPost, "/api/v1/auth/email/request", map[string]string{"email": "ops@example.rw"}).status)
	h.svc.WaitMail()
	assert.Empty(t, box.msgs)

	require.Equal(t, http.StatusOK, h.do(http.MethodPost, "/api/v1/auth/password/forgot", map[string]string{"email": "ops@example.rw"}).status)
	code := box.lastCode(t, h, "ops@example.rw")
	wrong := "000000"
	if code == wrong {
		wrong = "000001"
	}
	body := map[string]string{"email": "ops@example.rw", "code": wrong, "new_password": pwChanged}
	for range identity.OTPMaxAttempts {
		h.do(http.MethodPost, "/api/v1/auth/password/reset", body)
	}
	body["code"] = code
	assert.Equal(t, "otp_locked", h.do(http.MethodPost, "/api/v1/auth/password/reset", body).errCode())
}

func TestPasskeyNeedsThePassword(t *testing.T) {
	cfg := devCfg()
	cfg.PublicBaseURL = "http://localhost:5173"
	h := newHarness(t, cfg)
	token, _ := h.register(pwPhone, pwGood).data()["access_token"].(string)

	r := h.do(http.MethodPost, "/api/v1/auth/passkeys/options", map[string]string{"password": "not the password"}, withBearer(token))
	assert.Equal(t, "invalid_current_password", r.errCode())
	r = h.do(http.MethodPost, "/api/v1/auth/passkeys/options", map[string]string{"password": pwGood}, withBearer(token))
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	assert.NotEmpty(t, r.data()["session_id"])

	r = h.do(http.MethodPost, "/api/v1/auth/passkey/login/options", nil)
	require.Equal(t, http.StatusOK, r.status, "%s", r.raw)
	id, _ := r.data()["session_id"].(string)
	// A made-up answer is refused, and the challenge is spent.
	r = h.do(http.MethodPost, "/api/v1/auth/passkey/login", map[string]any{"session_id": id, "credential": map[string]any{}})
	assert.Equal(t, "passkey_failed", r.errCode())
}
