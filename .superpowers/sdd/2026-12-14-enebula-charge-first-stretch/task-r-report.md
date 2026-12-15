# Task R report: retention purge worker

Status: done. New package backend/internal/retention (Service.Purge, Worker), started from cmd/api next to the payments worker (own ctx, WaitGroup, stopped and waited before pool close). No migration.

Design:
- otp_codes: delete where GREATEST(expires_at, consumed_at) < now - OTP_RETENTION.
- refresh_tokens: purged by whole family. A row is dead at LEAST(expires_at, revoked_at). A row is deleted only when no row in its family is alive or dead for less than TOKEN_RETENTION, so R35 reuse detection (used/revoked token, revoked family) keeps its evidence inside the window. No FKs point at either table (refresh_tokens.user_id points out, ON DELETE CASCADE), nothing to cascade.
- Advisory lock (pg_try_advisory_lock on a dedicated connection, unlocked on fresh ctx, conn closed if unlock fails). Batch 1000, max 100 batches per statement per pass, 30s per-statement timeout, errors logged and next statement runs, one log line per pass with counts only.
- Config: RETENTION_INTERVAL (1h), OTP_RETENTION (24h), TOKEN_RETENTION (720h); .env.example, config.go docs, docs/safety-policy.md "Data retention".

Tests: retention (boundaries both sides, valid rows kept, family rules, batch and cap, advisory lock from another connection, cancelled ctx, validation, worker), config, cmd/api startRetention start/stop.
Note: implementation was written before the tests (not strict failing-first).

Pre-existing failure: cmd/migrate TestRun_StatusDownUp hardcodes version 14 but base has 15 migrations; unrelated to this task.

## Fix round 1 (R114: per-row token purge)
Whole-family rule replaced by per-row deletion (LEAST(expires_at, revoked_at) < cutoff). Verified against identity/service.go Refresh/revokeFamily: live rows never match; used-but-unexpired rows stay until expiry + window; revokeFamily revokes every unrevoked row so the family-revoked check holds inside the window; lost behaviour (replay beyond the window is plain invalid) documented in docs/safety-policy.md. Also: a Warn is logged when pg_try_advisory_lock errors, and the summary line is still emitted.
Tests (written first, both failed before the change): TestPurge_TokensBoundaryPerRow (old row deleted, live row kept in the same family), TestPurge_RotatedChainKeepsOnlyLiveAndInWindowRows.
Command: go test -race -count=1 ./internal/retention ./internal/identity ./internal/config ./cmd/api (with ENEBULA_TEST_ADMIN_URL sourced), gofmt -d ., go vet ./...
Result: retention, identity, config, cmd/api all ok (-race).
