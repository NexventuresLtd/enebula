package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type safeBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestRun_VersionAndHelp(t *testing.T) {
	var out, errOut safeBuf
	assert.Equal(t, 0, run(t.Context(), []string{"--version"}, env(nil), &out, &errOut))
	assert.Contains(t, out.String(), "ocpp-sim")
	assert.Contains(t, out.String(), "EnebulaSim")
	assert.Contains(t, out.String(), "sim-")

	out, errOut = safeBuf{}, safeBuf{}
	assert.Equal(t, 0, run(t.Context(), []string{"-h"}, env(nil), &out, &errOut))
	assert.Contains(t, errOut.String(), "SIMULATED")
}

func TestRun_BadCommandLineIsExitStatus2(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		env  map[string]string
		want string
	}{
		"no password":  {nil, nil, "DOVE_01_OCPP_PASSWORD"},
		"bad scenario": {[]string{"--scenario", "chaos"}, map[string]string{"DOVE_01_OCPP_PASSWORD": "s3cret"}, "scenario"},
		"bad level":    {[]string{"--log-level", "loud"}, map[string]string{"DOVE_01_OCPP_PASSWORD": "s3cret"}, "log-level"},
		"password arg": {[]string{"--password", "s3cret"}, nil, "password"},
	} {
		var out, errOut safeBuf
		code := run(t.Context(), tc.args, env(tc.env), &out, &errOut)
		assert.Equal(t, 2, code, name)
		assert.Contains(t, errOut.String(), tc.want, name)
		assert.NotContains(t, errOut.String()+out.String(), "s3cret", name)
	}
}

// ocppServer is a one-charger central system: it accepts the Basic credentials,
// answers BootNotification and everything else with an empty result.
func ocppServer(t *testing.T, user, password string, booted chan<- struct{}) *httptest.Server {
	t.Helper()
	up := websocket.Upgrader{Subprotocols: []string{"ocpp1.6"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != user || p != password || r.URL.Path != "/ocpp/"+user {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		for {
			_, data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			var arr []json.RawMessage
			if json.Unmarshal(data, &arr) != nil || len(arr) < 3 {
				continue
			}
			var id, action string
			_ = json.Unmarshal(arr[1], &id)
			_ = json.Unmarshal(arr[2], &action)
			res := map[string]any{}
			if action == "BootNotification" {
				res = map[string]any{"status": "Accepted", "currentTime": time.Now().UTC().Format(time.RFC3339), "interval": 30}
				select {
				case booted <- struct{}{}:
				default:
				}
			}
			_ = ws.WriteJSON([]any{3, id, res})
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRun_ConnectsBootsAndStopsCleanlyOnCancel(t *testing.T) {
	booted := make(chan struct{}, 1)
	srv := ocppServer(t, "DOVE-07", "pw-for-dove-07", booted)
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ocpp"

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out, errOut safeBuf
	code := make(chan int, 1)
	go func() {
		code <- run(ctx, []string{"--url", url, "--id", "DOVE-07", "--password-env", "MY_PW", "--power-kw", "7.4"},
			env(map[string]string{"MY_PW": "pw-for-dove-07"}), &out, &errOut)
	}()
	select {
	case <-booted:
	case c := <-code:
		t.Fatalf("exited with %d: %s", c, errOut.String())
	case <-time.After(10 * time.Second):
		t.Fatal("it did not boot")
	}
	cancel()
	select {
	case c := <-code:
		assert.Equal(t, 0, c, errOut.String())
	case <-time.After(10 * time.Second):
		t.Fatal("it did not stop on cancel")
	}

	// JSON log lines, each labelled simulated, none with the password.
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.NotEmpty(t, lines)
	for _, l := range lines {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(l), &m), l)
		assert.Equal(t, true, m["simulated"], l)
	}
	assert.NotContains(t, out.String()+errOut.String(), "pw-for-dove-07")
	assert.Contains(t, out.String(), `"action":"BootNotification"`)
}

func TestRun_WrongPasswordExitsWithAClearError(t *testing.T) {
	srv := ocppServer(t, "DOVE-07", "the-real-password", nil)
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ocpp"

	var out, errOut safeBuf
	done := make(chan int, 1)
	go func() {
		done <- run(t.Context(), []string{"--url", url, "--id", "DOVE-07", "--password-env", "MY_PW"},
			env(map[string]string{"MY_PW": "a-wrong-password"}), &out, &errOut)
	}()
	select {
	case code := <-done:
		assert.Equal(t, 1, code)
	case <-time.After(10 * time.Second):
		t.Fatal("it kept retrying after a 401")
	}
	assert.Contains(t, errOut.String(), "401")
	assert.Contains(t, errOut.String(), "not retrying")
	assert.NotContains(t, errOut.String()+out.String(), "a-wrong-password")
	assert.NotContains(t, errOut.String()+out.String(), "the-real-password")
}

func TestScrubRemovesTheSecret(t *testing.T) {
	assert.Equal(t, "x [redacted] y", scrub("x hunter2 y", "hunter2"))
	assert.Equal(t, "x y", scrub("x y", ""))
}
