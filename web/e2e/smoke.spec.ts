import { expect, test, type APIRequestContext } from '@playwright/test'

// Map renders, a top-up reaches "Successful", a live session updates.
// Needs the stack from scripts/dev.sh (fake NexPay, simulated DOVE chargers).

const adminEmail = process.env.E2E_ADMIN_EMAIL
const adminPassword = process.env.E2E_ADMIN_PASSWORD

interface Envelope<T> {
  data: T
}

async function api<T>(
  request: APIRequestContext,
  method: 'get' | 'post',
  path: string,
  opts: { token?: string; data?: unknown; headers?: Record<string, string> } = {},
): Promise<T> {
  const res = await request[method](path, {
    data: opts.data,
    headers: { ...(opts.token ? { Authorization: `Bearer ${opts.token}` } : {}), ...opts.headers },
  })
  expect(res.ok(), `${method} ${path} -> ${res.status()}`).toBeTruthy()
  return ((await res.json()) as Envelope<T>).data
}

// A fresh MTN number per run: 078 + 7 random digits.
function randomPhone(): string {
  return '078' + String(Math.floor(Math.random() * 9_000_000) + 1_000_000)
}

test('map, top-up and live session', async ({ page, request }) => {
  test.skip(!adminEmail || !adminPassword, 'set E2E_ADMIN_EMAIL and E2E_ADMIN_PASSWORD')

  // 1. The map page renders the map and lists the seeded station.
  await page.goto('/')
  await expect(page.locator('.leaflet-container')).toBeVisible()
  await expect(page.getByText('Dove Hotel Kigali').first()).toBeAttached() // the list may be hidden behind the map on a phone

  // 2. Sign up through the API (dev OTP echo); the refresh cookie lands in the
  //    browser context, so the app is signed in on the next load.
  const phone = randomPhone()
  const sent = await api<{ dev_code: string }>(page.request, 'post', '/api/v1/auth/otp/request', { data: { phone } })
  const signedIn = await api<{ access_token: string }>(page.request, 'post', '/api/v1/auth/otp/verify', {
    data: { phone, code: sent.dev_code },
  })
  const token = signedIn.access_token
  const pin = '4827'
  await api(page.request, 'post', '/api/v1/wallet/pin', { token, data: { pin } })

  // 3. Top up 5,000 RWF through the UI; fake NexPay confirms by webhook.
  await page.goto('/wallet/topup')
  await page.getByLabel('Amount (RWF)').fill('5000')
  await page.getByLabel('Mobile money number').fill('0780000001') // sandbox number: succeeds
  await page.getByRole('button', { name: 'Pay', exact: true }).click()
  await expect(page.getByText('Successful').first()).toBeVisible({ timeout: 60_000 })

  // 4. Start a session on whichever simulated charger is free.
  const admin = await api<{ access_token: string }>(request, 'post', '/api/v1/auth/staff/login', {
    data: { email: adminEmail, password: adminPassword },
  })
  let sessionId = ''
  await expect
    .poll(
      async () => {
        for (const identity of ['DOVE-01', 'DOVE-02']) {
          const target = await findConnector(request, admin.access_token, identity)
          if (!target) continue
          const qr = await api<{ token: string }>(request, 'post', `/api/v1/admin/connectors/${target}/qr?format=json`, {
            token: admin.access_token,
          })
          const resolved = await api<{ connector: { status: string } }>(request, 'get', `/api/v1/qr/${qr.token}`)
          if (resolved.connector.status !== 'available') continue
          const res = await request.post('/api/v1/charging/sessions', {
            headers: { Authorization: `Bearer ${token}`, 'Idempotency-Key': `pw-${Date.now()}-${identity}` },
            data: { connector_id: target, qr_token: qr.token, pin },
          })
          if (res.status() === 201) {
            sessionId = ((await res.json()) as Envelope<{ id: string }>).data.id
            return true
          }
        }
        return false
      },
      { timeout: 90_000, intervals: [2_000] },
    )
    .toBe(true)

  // 5. The live page shows charging and the energy figure moves by itself.
  await page.goto(`/session/${sessionId}`)
  const state = page.locator('[data-session-state]')
  await expect(state).toHaveAttribute('data-session-state', 'charging', { timeout: 60_000 })
  const energy = page.locator('dl, div').filter({ hasText: /^Energy/ }).first()
  const first = await energy.innerText()
  await expect.poll(async () => energy.innerText(), { timeout: 60_000, intervals: [2_000] }).not.toBe(first)

  // 6. Stop it, so the charger is free for the next viewport.
  await page.getByRole('button', { name: 'Stop charging' }).click()
  await expect(state).toHaveAttribute('data-session-state', /completed|finalising|stopping/, { timeout: 60_000 })
})

// findConnector returns the id of connector 1 of a seeded charger.
async function findConnector(request: APIRequestContext, token: string, identity: string): Promise<string | null> {
  const list = await api<Array<{ id: string; identity: string }>>(request, 'get', '/api/v1/admin/chargers?limit=100', { token })
  const c = list.find((x) => x.identity === identity)
  if (!c) return null
  const full = await api<{ connectors: Array<{ id: string; connector_no: number }> }>(
    request,
    'get',
    `/api/v1/admin/chargers/${c.id}`,
    { token },
  )
  return full.connectors.find((k) => k.connector_no === 1)?.id ?? null
}
