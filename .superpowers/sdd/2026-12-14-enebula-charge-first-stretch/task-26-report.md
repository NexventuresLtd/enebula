# Task 26 report (deployment, dev runner, e2e, docs), branch track-deploy

Steps 1 to 4 done. Steps 5 to 7 (ui verifying, start the real demo, parity) left to the controller.

## Done
- TRUSTED_PROXIES (Fiber trust-proxy, right-to-left walk, empty = trust nothing); tests: trusted header used, spoofed header from an untrusted peer ignored (real loopback socket).
- Config validation: MIN_TOPUP_RWF >= 1; TOKEN_RETENTION >= refresh lifetime (config.RefreshTokenLifetime, identity.RefreshTTL now uses it).
- deploy/: compose (postgis/postgis:18-3.6, redis:8, migrate, api, web+nginx, daily backup), nginx.conf (TLS, /api, /ocpp/ upgrade, CSP with OSM+Esri img-src, strict-origin-when-cross-origin, no-store on /api, query-free access log for /api/v1/ws and /api/v1/webhooks/intouchpay), backup.sh, env.example; two Dockerfiles; .dockerignore; CI workflow (go vet/test/e2e/govulncheck, web, shellcheck, image builds, nginx -t, compose config).
- scripts/dev.sh start|stop|status (pid files verified against /proc exe/cwd/cmdline; Redis only PINGed; ports overridable by env).
- backend/e2e: TestChargeFlow_EndToEnd and TestChargeFlow_SimulatorDrop_ReconcilesSession (real binaries, throwaway DB, private miniredis). web/e2e/smoke.spec.ts at 360x800, 768x1024, 1280x800 (Chrome channel).
- Docs: README, security, commissioning-dove (20 criteria, all not verified on hardware), user-guide, admin-guide, backup-recovery.

## Deviations
- e2e tops up 500 RWF (API run with MIN_TOPUP_RWF=500) and 350 kW simulator so it runs in seconds, not 5000 RWF.
- "admin reconciliation difference 0": no admin reconciliation endpoint exists on this branch; the test checks wallet.Verify plus deposits - charges - balance = 0 and held = 0 from the ledger.
- Fake NexPay keys are kept in .dev/ (git-ignored) instead of .env.local, because fake-nexpay makes new keys on each start.
- Web dev proxy target now follows API_PORT (default 8000).

## Not verified here
Docker images, compose, nginx.conf (no Docker/nginx), the PostGIS path, govulncheck, shellcheck (not installed; bash -n and sh -n only), any real hardware, real NexPay.

## Incident
An early Playwright run used the dev web server's hardcoded proxy to 127.0.0.1:8000, i.e. the live demo API, before the proxy was made configurable. It created one random-phone customer, a PIN and a simulated 5000 RWF top-up on the demo. Nothing was stopped or changed otherwise.
