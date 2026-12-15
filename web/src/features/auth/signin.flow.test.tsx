import { beforeEach, describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signedOut } from '../../test/render'
import { server, apiError, apiOk, serveConfig } from '../../test/server'
import { session } from '../../test/fixtures'
import { useAuth } from '../../app/auth.store'

async function openOtp(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole('button', { name: 'Sign in with an SMS code instead' }))
}

async function requestCode(user: ReturnType<typeof userEvent.setup>, phone = '0788 123 456') {
  await openOtp(user)
  const input = await screen.findByLabelText('Mobile number')
  await user.clear(input)
  await user.type(input, phone)
  await user.click(screen.getByRole('button', { name: 'Send code' }))
}

describe('customer sign-in with an SMS code (only when /config says it is available)', () => {
  beforeEach(() => serveConfig({ auth: { otp: true } }))

  it('sends the phone in international form, shows the Development code only when the API returns dev_code', async () => {
    signedOut()
    let sentPhone = ''
    server.use(
      http.post('*/api/v1/auth/otp/request', async ({ request }) => {
        sentPhone = ((await request.json()) as { phone: string }).phone
        return apiOk({ sent: true, expires_in: 300, dev_code: '481516' })
      }),
    )
    const user = userEvent.setup()
    renderApp('/signin')
    await requestCode(user)

    expect(await screen.findByRole('heading', { level: 1, name: 'Enter the code' })).toBeInTheDocument()
    expect(sentPhone).toBe('+250788123456')
    const note = screen.getByRole('note')
    expect(note).toHaveTextContent('Development code')
    expect(note).toHaveTextContent('481516')
  })

  it('shows no development hint when dev_code is absent', async () => {
    signedOut()
    server.use(http.post('*/api/v1/auth/otp/request', () => apiOk({ sent: true, expires_in: 300 })))
    const user = userEvent.setup()
    renderApp('/signin')
    await requestCode(user)
    await screen.findByRole('heading', { level: 1, name: 'Enter the code' })
    expect(screen.queryByText(/Development code/)).toBeNull()
    expect(screen.queryByRole('note')).toBeNull()
  })

  it('verifies the code, keeps the session in memory and returns to ?next', async () => {
    signedOut()
    server.use(
      http.post('*/api/v1/auth/otp/request', () => apiOk({ sent: true, expires_in: 300 })),
      http.post('*/api/v1/auth/otp/verify', () => apiOk(session('customer', 'fresh'))),
    )
    const user = userEvent.setup()
    const { router } = renderApp('/signin?next=%2Fhistory')
    await requestCode(user)
    await user.type(await screen.findByLabelText('6-digit code'), '123456')
    await user.click(screen.getByRole('button', { name: 'Verify and sign in' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/history'))
    expect(useAuth.getState().accessToken).toBe('fresh')
  })

  it('a wrong code is shown inline and does not sign anyone out', async () => {
    signedOut()
    server.use(
      http.post('*/api/v1/auth/otp/request', () => apiOk({ sent: true, expires_in: 300 })),
      http.post('*/api/v1/auth/otp/verify', () => apiError(401, 'otp_invalid', 'That code is not correct.')),
    )
    const user = userEvent.setup()
    const { router } = renderApp('/signin')
    await requestCode(user)
    await user.type(await screen.findByLabelText('6-digit code'), '000000')
    await user.click(screen.getByRole('button', { name: 'Verify and sign in' }))
    expect(await within(screen.getByRole('main')).findByRole('alert')).toHaveTextContent('That code is not correct. Check the SMS and try again.')
    expect(router.state.location.pathname).toBe('/signin')
  })

  it('403 use_staff_login points to staff sign-in', async () => {
    signedOut()
    server.use(
      http.post('*/api/v1/auth/otp/request', () => apiOk({ sent: true, expires_in: 300 })),
      http.post('*/api/v1/auth/otp/verify', () => apiError(403, 'use_staff_login', 'staff')),
    )
    const user = userEvent.setup()
    renderApp('/signin')
    await requestCode(user)
    await user.type(await screen.findByLabelText('6-digit code'), '123456')
    await user.click(screen.getByRole('button', { name: 'Verify and sign in' }))
    const alert = await within(screen.getByRole('main')).findByRole('alert')
    expect(alert).toHaveTextContent('This number belongs to a staff account')
    expect(screen.getByRole('link', { name: 'Go to staff sign-in' })).toHaveAttribute('href', '/staff/signin')
  })

  it('an empty number is refused before any request', async () => {
    signedOut()
    const user = userEvent.setup()
    renderApp('/signin')
    await openOtp(user)
    await user.clear(await screen.findByLabelText('Mobile number'))
    await user.click(screen.getByRole('button', { name: 'Send code' }))
    expect(await within(screen.getByRole('main')).findByRole('alert')).toHaveTextContent('Enter your mobile number.')
  })
})

describe('staff sign-in', () => {
  it('signs a partner in and lands on the partner portal', async () => {
    signedOut()
    let body: unknown
    server.use(
      http.post('*/api/v1/auth/staff/login', async ({ request }) => {
        body = await request.json()
        return apiOk(session('partner_admin', 'staff-tok'))
      }),
    )
    const user = userEvent.setup()
    const { router } = renderApp('/staff/signin')
    await user.type(await screen.findByLabelText('Email'), 'manager@hotel.rw')
    await user.type(screen.getByLabelText('Password'), 'correct horse')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/partner'))
    expect(body).toEqual({ email: 'manager@hotel.rw', password: 'correct horse' })
  })

  it('shows invalid_credentials inline', async () => {
    signedOut()
    server.use(http.post('*/api/v1/auth/staff/login', () => apiError(401, 'invalid_credentials', 'x')))
    const user = userEvent.setup()
    renderApp('/staff/signin')
    await user.type(await screen.findByLabelText('Email'), 'a@b.rw')
    await user.type(screen.getByLabelText('Password'), 'nope')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await within(screen.getByRole('main')).findByRole('alert')).toHaveTextContent('Email or password is incorrect.')
  })
})
