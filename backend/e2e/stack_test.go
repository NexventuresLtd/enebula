//go:build e2e

// Package e2e drives the real binaries (migrate, seed, fake-nexpay, api,
// ocpp-sim) against a throwaway database and a private in-memory Redis, over
// HTTP and OCPP, the way a customer and a charger would.
//
// It needs ENEBULA_TEST_ADMIN_URL (a role that may create databases; see
// scripts/dev-db.sh). It never touches the shared Redis and drops its
// database when it ends.
package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

var (
	buildOnce sync.Once
	binDir    string
	buildErr  error
)

func backendDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Dir(filepath.Dir(file))
}

// binaries builds every command once per test process.
func binaries(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		binDir, buildErr = os.MkdirTemp("", "ebc-e2e-bin-")
		if buildErr != nil {
			return
		}
		for _, c := range []string{"api", "migrate", "seed", "fake-nexpay", "ocpp-sim"} {
			cmd := exec.Command("go", "build", "-o", filepath.Join(binDir, c), "./cmd/"+c)
			cmd.Dir = backendDir()
			if out, err := cmd.CombinedOutput(); err != nil {
				buildErr = fmt.Errorf("go build %s: %v\n%s", c, err, out)
				return
			}
		}
	})
	require.NoError(t, buildErr)
	return binDir
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// baseEnv is the only environment a child process gets: no inherited
// DATABASE_URL, REDIS_URL or secrets.
func baseEnv(kv ...string) []string {
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "ENEBULA_ENV=development"}
	return append(env, kv...)
}

// logBuf is a goroutine-safe buffer for a child's output.
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logBuf) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// start runs a long-lived child and stops it (SIGINT, then kill) at cleanup.
func start(t *testing.T, name, bin string, env []string, args ...string) *logBuf {
	t.Helper()
	out := &logBuf{}
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = out, out
	require.NoError(t, cmd.Start(), name)
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		if t.Failed() {
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			if len(lines) > 25 {
				lines = lines[len(lines)-25:]
			}
			t.Logf("--- %s output (last lines) ---\n%s", name, strings.Join(lines, "\n"))
		}
	})
	return out
}

func run(t *testing.T, bin string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s %v\n%s", filepath.Base(bin), args, out)
	return string(out)
}

func eventually(t *testing.T, what string, within time.Duration, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", within, what)
}

// stack is one running system.
type stack struct {
	t          *testing.T
	api        string // http://host:port
	pool       *pgxpool.Pool
	adminEmail string
	adminPass  string
	envFile    string
	bin        string
	ocppAddr   string
	apiLog     *logBuf
}

type stackOpts struct {
	extraAPIEnv []string
}

// newStack builds a database, migrates and seeds it, and starts fake NexPay
// and the API (with its OCPP gateway on its own port).
func newStack(t *testing.T, o stackOpts) *stack {
	t.Helper()
	adminURL := os.Getenv("ENEBULA_TEST_ADMIN_URL")
	if adminURL == "" {
		t.Fatal("ENEBULA_TEST_ADMIN_URL is not set (the e2e test needs a role that can create databases; see scripts/dev-db.sh)")
	}
	bin := binaries(t)
	ctx := context.Background()

	// A throwaway database.
	name := "enebula_e2e_" + randHex(6)
	admin, err := pgxpool.New(ctx, adminURL)
	require.NoError(t, err)
	_, err = admin.Exec(ctx, "CREATE DATABASE "+name)
	require.NoError(t, err)
	u, err := url.Parse(adminURL)
	require.NoError(t, err)
	u.Path = "/" + name
	dbURL := u.String()
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		admin.Close()
	})
	pool, err := pgxpool.New(ctx, dbURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	// A private Redis (never the shared one).
	mr, err := miniredis.Run()
	require.NoError(t, err)
	t.Cleanup(mr.Close)

	dir := t.TempDir()
	s := &stack{t: t, pool: pool, bin: bin, envFile: filepath.Join(dir, "env"),
		adminEmail: "ops-" + randHex(3) + "@example.test", adminPass: randHex(16)}
	dbEnv := baseEnv("DATABASE_URL=" + dbURL)

	run(t, filepath.Join(bin, "migrate"), dbEnv, "up")
	run(t, filepath.Join(bin, "seed"), dbEnv,
		"--file", filepath.Join(backendDir(), "seeds", "dove.json"), "--env-file", s.envFile)

	// Fake NexPay, settling every top-up to the API's webhook.
	apiAddr, nexAddr := freeAddr(t), freeAddr(t)
	s.api, s.ocppAddr = "http://"+apiAddr, freeAddr(t)
	keyFile, whFile := filepath.Join(dir, "client.pem"), filepath.Join(dir, "webhook.key")
	nexLog := start(t, "fake-nexpay", filepath.Join(bin, "fake-nexpay"), baseEnv(),
		"--addr", nexAddr, "--client-key-out", keyFile, "--webhook-key-out", whFile,
		"--webhook-url", s.api+"/api/v1/webhooks/nexpay", "--settle-after", "1s")
	var keyID string
	eventually(t, "fake-nexpay to listen", 20*time.Second, func() bool {
		m := regexp.MustCompile(`client_key_id=(\S+)`).FindStringSubmatch(nexLog.String())
		if m == nil {
			return false
		}
		keyID = m[1]
		return true
	})
	whKey, err := os.ReadFile(whFile)
	require.NoError(t, err)

	env := baseEnv(append([]string{
		"DATABASE_URL=" + dbURL, "REDIS_URL=redis://" + mr.Addr() + "/0",
		"HTTP_ADDR=" + apiAddr, "OCPP_ADDR=" + s.ocppAddr,
		"PUBLIC_BASE_URL=http://localhost:5273", "CORS_ORIGINS=http://localhost:5273",
		"JWT_SECRET=" + randHex(24), "OTP_DEV_ECHO=true", "ALLOW_SIMULATED_CHARGERS=true",
		"OPS_ADMIN_EMAIL=" + s.adminEmail, "OPS_ADMIN_PASSWORD=" + s.adminPass,
		"PAYMENT_DEFAULT=nexpay", "NEXPAY_BASE_URL=http://" + nexAddr, "NEXPAY_KEY_ID=" + keyID,
		"NEXPAY_PRIVATE_KEY=" + keyFile, "NEXPAY_WEBHOOK_KEY=" + strings.TrimSpace(string(whKey)),
	}, o.extraAPIEnv...)...)
	s.apiLog = start(t, "api", filepath.Join(bin, "api"), env)
	eventually(t, "the API to be healthy", 30*time.Second, func() bool {
		resp, err := http.Get(s.api + "/api/v1/health")
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode == 200
	})
	return s
}

// startCharger runs a simulated charger with the seeded password.
func (s *stack) startCharger(id string, extra ...string) *logBuf {
	s.t.Helper()
	key := strings.ReplaceAll(id, "-", "_") + "_OCPP_PASSWORD"
	f, err := os.Open(s.envFile)
	require.NoError(s.t, err)
	defer func() { _ = f.Close() }()
	var pw string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok && k == key {
			pw = v
		}
	}
	require.NotEmpty(s.t, pw, "seed wrote no password for %s", id)
	args := append([]string{"--id", id, "--url", "ws://" + s.ocppAddr + "/ocpp", "--password-env", key}, extra...)
	return start(s.t, "ocpp-sim "+id, filepath.Join(s.bin, "ocpp-sim"), baseEnv(key+"="+pw), args...)
}

// call is one JSON request; it returns the status and the decoded body.
func (s *stack) call(method, path, token string, body any, hdr ...string) (int, map[string]any) {
	s.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(s.t, err)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, s.api+path, rd)
	require.NoError(s.t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(s.t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

// dig reads a nested value, e.g. dig(m, "data", "user", "id").
func dig(m map[string]any, path ...string) any {
	var cur any = m
	for _, p := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[p]
	}
	return cur
}

func str(v any) string { s, _ := v.(string); return s }
func num(v any) int64  { f, _ := v.(float64); return int64(f) }
