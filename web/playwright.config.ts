import { defineConfig } from '@playwright/test'

// End-to-end smoke test against a RUNNING stack (scripts/dev.sh start, or any
// deployment). It uses the installed Google Chrome (no browser download).
//
//   E2E_BASE_URL         where the web app is served (default http://localhost:5273)
//   E2E_ADMIN_EMAIL/_PASSWORD   the ops admin (OPS_ADMIN_EMAIL / OPS_ADMIN_PASSWORD
//                        in .env.local), used to issue a charger's QR token
//
// Runs one viewport after another (they share two simulated chargers).
const sizes = [
  { name: 'phone-360x800', width: 360, height: 800 },
  { name: 'tablet-768x1024', width: 768, height: 1024 },
  { name: 'desktop-1280x800', width: 1280, height: 800 },
]

export default defineConfig({
  testDir: 'e2e',
  workers: 1,
  fullyParallel: false,
  timeout: 180_000,
  expect: { timeout: 20_000 },
  reporter: [['list']],
  use: {
    baseURL: process.env.E2E_BASE_URL ?? 'http://localhost:5273',
    channel: 'chrome',
    trace: 'retain-on-failure',
  },
  projects: sizes.map((s) => ({
    name: s.name,
    use: { viewport: { width: s.width, height: s.height } },
  })),
})
