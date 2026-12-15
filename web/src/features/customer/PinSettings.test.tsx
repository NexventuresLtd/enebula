import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { makeWallet, serveWallet } from '../../test/customer'
import { useAuth } from '../../app/auth.store'
import { setLanguage } from '../../i18n'

function serveSetPin(reply: (body: Record<string, unknown>) => Response | Promise<Response>) {
  const bodies: Record<string, unknown>[] = []
  server.use(
    http.post('*/api/v1/wallet/pin', async ({ request }) => {
      const body = (await request.json()) as Record<string, unknown>
      bodies.push(body)
      return reply(body)
    }),
  )
  return bodies
}

const field = (name: string) => screen.getByLabelText(name, { selector: 'input' }) as HTMLInputElement

describe('PinSettings: first PIN', () => {
  it('asks for a new PIN and its confirmation, as masked numeric fields with a show/hide button', async () => {
    serveWallet(makeWallet({ has_pin: false }))
    signInAs('customer')
    renderApp('/wallet/pin')
    expect(await screen.findByRole('heading', { level: 1, name: 'Set your PIN' })).toBeInTheDocument()
    for (const name of ['New PIN', 'Confirm new PIN']) {
      const input = field(name)
      expect(input).toHaveAttribute('type', 'password')
      expect(input).toHaveAttribute('inputmode', 'numeric')
      expect(input).toHaveAttribute('autocomplete', 'off')
      expect(input).toHaveAttribute('maxlength', '4')
    }
    expect(screen.queryByLabelText('Current PIN', { selector: 'input' })).toBeNull()
    expect(screen.getAllByRole('button', { name: 'Show PIN' })).toHaveLength(2)
  })

  it('only digits are typed, at most four', async () => {
    serveWallet(makeWallet({ has_pin: false }))
    signInAs('customer')
    renderApp('/wallet/pin')
    await screen.findByRole('heading', { level: 1, name: 'Set your PIN' })
    await userEvent.type(field('New PIN'), '12ab3456')
    expect(field('New PIN').value).toBe('1234')
  })

  it('refuses a PIN that is not 4 digits or does not match, without calling the API', async () => {
    serveWallet(makeWallet({ has_pin: false }))
    const bodies = serveSetPin(() => apiOk(makeWallet()))
    signInAs('customer')
    renderApp('/wallet/pin')
    await screen.findByRole('heading', { level: 1, name: 'Set your PIN' })
    await userEvent.type(field('New PIN'), '12')
    await userEvent.click(screen.getByRole('button', { name: 'Save PIN' }))
    expect(await screen.findByText('Your PIN must be exactly 4 digits.')).toBeInTheDocument()

    await userEvent.type(field('New PIN'), '34')
    await userEvent.type(field('Confirm new PIN'), '1235')
    await userEvent.click(screen.getByRole('button', { name: 'Save PIN' }))
    expect(await screen.findByText('The two PINs are not the same.')).toBeInTheDocument()
    expect(bodies).toHaveLength(0)
  })

  it('saves the first PIN (no current PIN in the request), then goes back to the wallet', async () => {
    serveWallet(makeWallet({ has_pin: false }))
    server.use(http.get('*/api/v1/wallet/ledger', () => apiOk([], { total: 0, limit: 20, offset: 0 })))
    const bodies = serveSetPin(() => apiOk(makeWallet({ has_pin: true })))
    signInAs('customer')
    const { router } = renderApp('/wallet/pin')
    await screen.findByRole('heading', { level: 1, name: 'Set your PIN' })
    await userEvent.type(field('New PIN'), '4821')
    await userEvent.type(field('Confirm new PIN'), '4821')
    await userEvent.click(screen.getByRole('button', { name: 'Save PIN' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/wallet'))
    expect(bodies).toEqual([{ pin: '4821' }])
    expect(await screen.findByText('Your PIN was saved.')).toBeInTheDocument()
    // the PIN is not kept anywhere
    expect(JSON.stringify({ ...localStorage })).not.toContain('4821')
    expect(JSON.stringify({ ...sessionStorage })).not.toContain('4821')
    expect(router.state.location.search).not.toContain('4821')
  })

  it('an invalid_pin answer from the server is shown translated and keeps the form', async () => {
    serveWallet(makeWallet({ has_pin: false }))
    serveSetPin(() => apiError(400, 'invalid_pin'))
    signInAs('customer')
    renderApp('/wallet/pin')
    await screen.findByRole('heading', { level: 1, name: 'Set your PIN' })
    await userEvent.type(field('New PIN'), '1234')
    await userEvent.type(field('Confirm new PIN'), '1234')
    await userEvent.click(screen.getByRole('button', { name: 'Save PIN' }))
    expect((await screen.findByText('Your PIN must be exactly 4 digits.')).closest('[role="alert"]')).not.toBeNull()
    expect(field('New PIN')).toBeInTheDocument()
  })
})

describe('PinSettings: change PIN', () => {
  it('also asks for the current PIN and sends it as current_pin', async () => {
    serveWallet(makeWallet({ has_pin: true }))
    server.use(http.get('*/api/v1/wallet/ledger', () => apiOk([], { total: 0, limit: 20, offset: 0 })))
    const bodies = serveSetPin(() => apiOk(makeWallet()))
    signInAs('customer')
    const { router } = renderApp('/wallet/pin')
    expect(await screen.findByRole('heading', { level: 1, name: 'Change PIN' })).toBeInTheDocument()
    await userEvent.type(field('Current PIN'), '1111')
    await userEvent.type(field('New PIN'), '2222')
    await userEvent.type(field('Confirm new PIN'), '2222')
    await userEvent.click(screen.getByRole('button', { name: 'Save PIN' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/wallet'))
    expect(bodies).toEqual([{ pin: '2222', current_pin: '1111' }])
  })

  it('a wrong current PIN (401 wrong_pin) shows the attempts left, keeps the form and does NOT end the session (R44)', async () => {
    serveWallet(makeWallet({ has_pin: true }))
    let refreshCalls = 0
    server.use(
      http.post('*/api/v1/auth/refresh', () => {
        refreshCalls++
        return apiError(401, 'refresh_invalid')
      }),
    )
    serveSetPin(() => apiError(401, 'wrong_pin', 'That PIN is not correct.', { attempts_left: 2 }))
    signInAs('customer')
    const { router } = renderApp('/wallet/pin')
    await screen.findByRole('heading', { level: 1, name: 'Change PIN' })
    await userEvent.type(field('Current PIN'), '0000')
    await userEvent.type(field('New PIN'), '2222')
    await userEvent.type(field('Confirm new PIN'), '2222')
    await userEvent.click(screen.getByRole('button', { name: 'Save PIN' }))
    expect(await screen.findByText('That PIN is not correct. 2 attempts left.')).toBeInTheDocument()
    expect(refreshCalls).toBe(0)
    expect(useAuth.getState().status).toBe('authenticated')
    expect(router.state.location.pathname).toBe('/wallet/pin')
    expect(field('Current PIN').value).toBe('') // the wrong PIN is cleared, the rest is kept
    expect(field('New PIN').value).toBe('2222')
    expect(field('Current PIN')).toHaveFocus()
  })

  it('a locked wallet (423 pin_locked) says how to unlock it', async () => {
    serveWallet(makeWallet({ has_pin: true }))
    serveSetPin(() => apiError(423, 'pin_locked'))
    signInAs('customer')
    renderApp('/wallet/pin')
    await screen.findByRole('heading', { level: 1, name: 'Change PIN' })
    await userEvent.type(field('Current PIN'), '0000')
    await userEvent.type(field('New PIN'), '2222')
    await userEvent.type(field('Confirm new PIN'), '2222')
    await userEvent.click(screen.getByRole('button', { name: 'Save PIN' }))
    expect((await screen.findByText('Your wallet is locked after 3 wrong PINs. Try again later, or contact support at info@enebularw.com.')).closest('[role="alert"]')).not.toBeNull()
  })

  it('is translated', async () => {
    await setLanguage('fr')
    serveWallet(makeWallet({ has_pin: true }))
    signInAs('customer')
    renderApp('/wallet/pin')
    expect(await screen.findByRole('heading', { level: 1, name: 'Changer le code PIN' })).toBeInTheDocument()
  })
})
