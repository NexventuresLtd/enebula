import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { HttpResponse } from 'msw'
import { http } from 'msw'
import { renderApp, signInAs, signedOut } from '../test/render'
import { server, apiOk, apiError } from '../test/server'
import { session } from '../test/fixtures'
import type { Role } from './roles'

async function landsOn(path: string, expected: string) {
  const { router } = renderApp(path)
  await waitFor(() => expect(router.state.location.pathname).toBe(expected))
  return router
}

describe('route guards', () => {
  it('anonymous visitor on a customer page goes to sign-in with a return path', async () => {
    signedOut()
    const router = await landsOn('/wallet', '/signin')
    expect(router.state.location.search).toBe('?next=%2Fwallet')
    expect(await screen.findByRole('heading', { level: 1, name: /sign in/i })).toBeInTheDocument()
  })

  it('anonymous visitor on admin or partner pages goes to staff sign-in', async () => {
    signedOut()
    await landsOn('/admin/stations', '/staff/signin')
    expect(await screen.findByLabelText(/email/i)).toBeInTheDocument()
  })

  it('anonymous visitor on /partner goes to staff sign-in', async () => {
    signedOut()
    await landsOn('/partner', '/staff/signin')
  })

  it('the map (home) and QR landing are public', async () => {
    signedOut()
    await landsOn('/', '/')
    expect(await screen.findByRole('navigation', { name: /main/i })).toBeInTheDocument()
  })

  it.each<[Role, string, string]>([
    ['customer', '/admin', '/'],
    ['customer', '/partner/sessions', '/'],
    ['operations_manager', '/wallet', '/admin'],
    ['support_agent', '/partner', '/admin'],
    ['super_admin', '/history', '/admin'],
    ['partner_admin', '/admin', '/partner'],
    ['partner_staff', '/wallet', '/partner'],
  ])('%s opening %s is sent to %s', async (role, path, expected) => {
    signInAs(role)
    await landsOn(path, expected)
  })

  it.each<[Role, string]>([
    ['customer', '/wallet'],
    ['customer', '/history'],
    ['enebula_admin', '/admin'],
    ['station_manager', '/admin/chargers'],
    ['partner_admin', '/partner/sessions'],
  ])('%s may open %s', async (role, path) => {
    signInAs(role, ['chargers:read'])
    await landsOn(path, path)
  })

  it('a signed-in user opening a sign-in page is sent home', async () => {
    signInAs('partner_staff')
    await landsOn('/staff/signin', '/partner')
  })

  it('restores the session from the refresh cookie before deciding', async () => {
    server.use(http.post('*/api/v1/auth/refresh', () => apiOk(session('customer', 'restored'))))
    // status stays "unknown" (set by the test setup): the app bootstraps first
    await landsOn('/history', '/history')
  })

  it('a network failure at start-up shows a retryable error instead of sending people to sign-in', async () => {
    let fail = true
    server.use(http.post('*/api/v1/auth/refresh', () => (fail ? HttpResponse.error() : apiOk(session('customer', 'back')))))
    const user = userEvent.setup()
    const { router } = renderApp('/wallet')
    const main = await screen.findByRole('main')
    const alert = await within(main).findByRole('alert')
    expect(alert).toHaveTextContent('Could not reach the server.')
    expect(router.state.location.pathname).toBe('/wallet')

    fail = false
    await user.click(within(alert).getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/wallet'))
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull())
    expect(await screen.findByRole('heading', { level: 1, name: 'Wallet' })).toBeInTheDocument()
  })

  it('a 5xx at start-up also shows the retryable error', async () => {
    server.use(http.post('*/api/v1/auth/refresh', () => apiError(503, 'temporarily_unavailable', 'x')))
    const { router } = renderApp('/admin')
    expect(await screen.findByRole('button', { name: 'Try again' })).toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/admin')
  })
})
