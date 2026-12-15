import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signedOut } from '../../test/render'
import { server, apiOk, serveConfig } from '../../test/server'

afterEach(() => vi.useRealTimers())
beforeEach(() => serveConfig({ auth: { otp: true } }))

describe('customer sign-in: prefilled +250 and resend cooldown', () => {
  it('typing 0788… after the prefilled +250 sends +250788… (trunk 0 dropped)', async () => {
    signedOut()
    let sentPhone = ''
    server.use(
      http.post('*/api/v1/auth/otp/request', async ({ request }) => {
        sentPhone = ((await request.json()) as { phone: string }).phone
        return apiOk({ sent: true, expires_in: 300 })
      }),
    )
    const user = userEvent.setup()
    renderApp('/signin')
    await user.click(await screen.findByRole('button', { name: 'Sign in with an SMS code instead' }))
    const input = await screen.findByLabelText('Mobile number')
    expect(input).toHaveValue('+250')
    await user.type(input, '0788 123 456') // no clear: the prefilled path
    await user.click(screen.getByRole('button', { name: 'Send code' }))
    await screen.findByRole('heading', { level: 1, name: 'Enter the code' })
    expect(sentPhone).toBe('+250788123456')
  })

  it('"Send a new code" waits 30 seconds with a visible countdown', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] })
    signedOut()
    let requests = 0
    server.use(
      http.post('*/api/v1/auth/otp/request', () => {
        requests++
        return apiOk({ sent: true, expires_in: 300 })
      }),
    )
    const user = userEvent.setup()
    renderApp('/signin')
    await user.click(await screen.findByRole('button', { name: 'Sign in with an SMS code instead' }))
    await user.type(await screen.findByLabelText('Mobile number'), '788123456')
    await user.click(screen.getByRole('button', { name: 'Send code' }))
    await screen.findByRole('heading', { level: 1, name: 'Enter the code' })

    const waiting = screen.getByRole('button', { name: 'Send a new code in 30 s' })
    expect(waiting).toBeDisabled()
    act(() => vi.advanceTimersByTime(10_000))
    expect(screen.getByRole('button', { name: 'Send a new code in 20 s' })).toBeDisabled()
    act(() => vi.advanceTimersByTime(20_000))
    const resend = screen.getByRole('button', { name: 'Send a new code' })
    expect(resend).toBeEnabled()

    await user.click(resend)
    await screen.findByRole('button', { name: 'Send a new code in 30 s' })
    expect(requests).toBe(2)
  })
})
