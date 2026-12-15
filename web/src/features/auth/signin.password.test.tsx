import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderApp, signedOut } from '../../test/render'
import { server, apiError, apiOk, serveConfig } from '../../test/server'
import { session } from '../../test/fixtures'
import { useAuth } from '../../app/auth.store'
import { setLanguage } from '../../i18n'

// Obviously fake credentials: only ever used against the mock API.
const FAKE_PHONE = '0780000000'
const FAKE_PASSWORD = 'fake-pass-1234'

const phoneField = () => screen.findByLabelText('Mobile number')
const passwordField = () => screen.getByLabelText(/^(Password|Choose a password)$/, { selector: 'input' })

async function fillSignIn(user: ReturnType<typeof userEvent.setup>) {
  await user.clear(await phoneField())
  await user.type(screen.getByLabelText('Mobile number'), FAKE_PHONE)
  await user.type(passwordField(), FAKE_PASSWORD)
}

function serveLogin(reply: (body: Record<string, string>) => Response | Promise<Response>) {
  const calls: Record<string, string>[] = []
  server.use(
    http.post('*/api/v1/auth/login', async ({ request }) => {
      const body = (await request.json()) as Record<string, string>
      calls.push(body)
      return reply(body)
    }),
  )
  return calls
}

describe('customer sign-in: password mode (the default)', () => {
  it('asks for the phone and a password in the shared secret field, with show/hide, right autocomplete and 44 px targets', async () => {
    signedOut()
    renderApp('/signin')
    const phone = await phoneField()
    expect(phone).toHaveAttribute('autocomplete', 'username tel')
    expect(phone).toHaveClass('min-h-11')
    const pw = passwordField()
    expect(pw).toHaveAttribute('type', 'password')
    expect(pw).toHaveAttribute('autocomplete', 'current-password')
    expect(pw).toHaveClass('min-h-11')
    const toggle = screen.getByRole('button', { name: 'Show password' })
    expect(toggle).toHaveClass('w-11')
    await userEvent.click(toggle)
    expect(pw).toHaveAttribute('type', 'text')
    expect(screen.getByRole('button', { name: 'Hide password' })).toBeInTheDocument()
    // the form never falls back to a GET that would put the password in the address
    expect(pw.closest('form')).toHaveAttribute('method', 'post')
    expect(screen.getByRole('button', { name: 'Sign in' })).toBeInTheDocument()
  })

  it('never shows the SMS code option when /config says codes are unavailable', async () => {
    signedOut()
    renderApp('/signin')
    await phoneField()
    expect(screen.queryByRole('button', { name: 'Sign in with an SMS code instead' })).toBeNull()
    expect(screen.queryByText('Send code')).toBeNull()
  })

  it('offers the SMS code option only when /config says codes are available', async () => {
    signedOut()
    serveConfig({ auth: { otp: true } })
    renderApp('/signin')
    expect(await screen.findByRole('button', { name: 'Sign in with an SMS code instead' })).toBeInTheDocument()
  })

  it('falls back to password-only when /config cannot be read', async () => {
    signedOut()
    server.use(http.get('*/api/v1/config', () => HttpResponse.error()))
    renderApp('/signin')
    expect(await phoneField()).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Sign in with an SMS code instead' })).toBeNull()
  })

  it('is the SMS form when the API offers only codes', async () => {
    signedOut()
    serveConfig({ auth: { password: false, otp: true } })
    renderApp('/signin')
    expect(await screen.findByRole('button', { name: 'Send code' })).toBeInTheDocument()
  })

  it('signs in with the phone in international form, keeps the session in memory and returns to ?next (QR sticker kept intact)', async () => {
    signedOut()
    const calls = serveLogin(() => apiOk(session('customer', 'fresh')))
    const user = userEvent.setup()
    const { router } = renderApp(`/signin?next=${encodeURIComponent('/charge/conn-1?qr=tok-1')}`)
    expect(await screen.findByText('Sign in to start charging.')).toBeInTheDocument()
    await fillSignIn(user)
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/charge/conn-1'))
    expect(router.state.location.search).toBe('?qr=tok-1')
    expect(calls).toEqual([{ phone: '+250780000000', password: FAKE_PASSWORD }])
    expect(useAuth.getState().accessToken).toBe('fresh')
    // the password is nowhere in the address or in a storage
    expect(router.state.location.pathname + router.state.location.search).not.toContain(FAKE_PASSWORD)
    expect(JSON.stringify({ ...localStorage })).not.toContain(FAKE_PASSWORD)
    expect(JSON.stringify({ ...sessionStorage })).not.toContain(FAKE_PASSWORD)
  })

  it('goes home when there is no ?next, and ignores an off-site ?next', async () => {
    signedOut()
    serveLogin(() => apiOk(session('customer', 'fresh')))
    const user = userEvent.setup()
    const { router } = renderApp('/signin?next=%2F%2Fevil.example')
    await fillSignIn(user)
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/'))
  })

  it('invalid_credentials gives one generic message (not saying what was wrong), clears the password and focuses it', async () => {
    signedOut()
    serveLogin(() => apiError(401, 'invalid_credentials', 'x'))
    const user = userEvent.setup()
    const { router } = renderApp('/signin')
    await fillSignIn(user)
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    const alert = await within(screen.getByRole('main')).findByRole('alert')
    expect(alert).toHaveTextContent('Phone number or password is incorrect.')
    expect(passwordField()).toHaveValue('')
    expect(passwordField()).toHaveFocus()
    expect(router.state.location.pathname).toBe('/signin')
    expect(useAuth.getState().accessToken).toBeNull()
  })

  it('an empty password is refused before any request, and the field gets the focus', async () => {
    signedOut()
    const calls = serveLogin(() => apiOk(session('customer')))
    const user = userEvent.setup()
    renderApp('/signin')
    await user.type(await phoneField(), FAKE_PHONE.slice(1))
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByText('Enter your password.')).toBeInTheDocument()
    expect(passwordField()).toHaveFocus()
    expect(passwordField()).toHaveAttribute('aria-invalid', 'true')
    expect(calls).toHaveLength(0)
  })

  it('an empty phone is refused before any request, and the field gets the focus', async () => {
    signedOut()
    const user = userEvent.setup()
    renderApp('/signin')
    await user.type(await screen.findByLabelText(/^Password$/, { selector: 'input' }), FAKE_PASSWORD)
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByText('Enter your mobile number.')).toBeInTheDocument()
    expect(screen.getByLabelText('Mobile number')).toHaveFocus()
  })

  it('429 says how many seconds to wait (Retry-After) in an alert', async () => {
    signedOut()
    serveLogin(() => HttpResponse.json({ error: { code: 'rate_limited', message: 'x', request_id: 'r' } }, { status: 429, headers: { 'Retry-After': '42' } }))
    const user = userEvent.setup()
    renderApp('/signin')
    await fillSignIn(user)
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await within(screen.getByRole('main')).findByRole('alert')).toHaveTextContent('Too many attempts. Try again in 42 seconds.')
  })

  it('429 without a usable Retry-After still says to wait', async () => {
    signedOut()
    serveLogin(() => apiError(429, 'rate_limited'))
    const user = userEvent.setup()
    renderApp('/signin')
    await fillSignIn(user)
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await within(screen.getByRole('main')).findByRole('alert')).toHaveTextContent('Too many attempts. Please wait and try again.')
  })

  it('says there is no SMS or e-mail reset and points to support', async () => {
    signedOut()
    renderApp('/signin')
    expect(await screen.findByText(/There is no SMS or e-mail reset/)).toHaveTextContent('info@enebularw.com')
  })

  it('keeps the Terms and Privacy links and the staff link on the screen', async () => {
    signedOut()
    renderApp('/signin')
    await phoneField()
    expect(screen.getAllByRole('link', { name: 'Terms & Conditions' })[0]).toHaveAttribute('href', '/terms')
    expect(screen.getAllByRole('link', { name: 'Privacy Policy' })[0]).toHaveAttribute('href', '/privacy')
    expect(screen.getByRole('link', { name: /Staff or partner/ })).toHaveAttribute('href', '/staff/signin')
  })

  it.each([
    ['rw', 'Nimero ya telefoni cyangwa ijambo ry\'ibanga si byo.'],
    ['fr', 'Numéro de téléphone ou mot de passe incorrect.'],
  ] as const)('shows the generic sign-in failure in %s', async (lng, text) => {
    await setLanguage(lng)
    signedOut()
    serveLogin(() => apiError(401, 'invalid_credentials'))
    const user = userEvent.setup()
    renderApp('/signin')
    await user.clear(await screen.findByRole('textbox', { name: /.+/ }))
    await user.type(screen.getByRole('textbox', { name: /.+/ }), FAKE_PHONE)
    await user.type(document.querySelector('input[type="password"]')!, FAKE_PASSWORD)
    await user.click(screen.getByRole('button', { name: /^(Injira|Se connecter)$/ }))
    expect(await within(screen.getByRole('main')).findByRole('alert')).toHaveTextContent(text)
  })
})

describe('customer sign-in: create an account', () => {
  async function openRegister(user: ReturnType<typeof userEvent.setup>) {
    await user.click(await screen.findByRole('button', { name: 'New here? Create an account' }))
    await screen.findByRole('heading', { level: 1, name: 'Create an account' })
  }
  function serveRegister(reply: (body: Record<string, string>) => Response | Promise<Response>) {
    const calls: Record<string, string>[] = []
    server.use(
      http.post('*/api/v1/auth/register', async ({ request }) => {
        const body = (await request.json()) as Record<string, string>
        calls.push(body)
        return reply(body)
      }),
    )
    return calls
  }

  it('shows the password policy the API enforces, an optional name, and the new-password autocomplete', async () => {
    signedOut()
    const user = userEvent.setup()
    renderApp('/signin')
    await openRegister(user)
    expect(screen.getByText(/At least 8 characters \(at most 72\)/)).toBeInTheDocument()
    const pw = passwordField()
    expect(pw).toHaveAttribute('autocomplete', 'new-password')
    expect(pw).toHaveAccessibleDescription(/At least 8 characters/)
    expect(screen.getByRole('button', { name: 'Show password' })).toBeInTheDocument()
    expect(screen.getByLabelText(/Your name/)).toHaveAttribute('autocomplete', 'name')
    expect(screen.getByLabelText(/Your name/)).toHaveClass('min-h-11')
    expect(screen.getByText('(optional)')).toBeInTheDocument()
  })

  it('registers (name only when given), signs in and returns to ?next', async () => {
    signedOut()
    const calls = serveRegister(() => apiOk(session('customer', 'new-tok', { phone_verified: false, has_password: true })))
    const user = userEvent.setup()
    const { router } = renderApp('/signin?next=%2Fhistory')
    await openRegister(user)
    await user.clear(screen.getByLabelText('Mobile number'))
    await user.type(screen.getByLabelText('Mobile number'), FAKE_PHONE)
    await user.type(screen.getByLabelText(/Your name/), '  Test Person ')
    await user.type(passwordField(), FAKE_PASSWORD)
    await user.click(screen.getByRole('button', { name: 'Create account' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/history'))
    expect(calls).toEqual([{ phone: '+250780000000', password: FAKE_PASSWORD, full_name: 'Test Person' }])
    expect(useAuth.getState().user?.phone_verified).toBe(false)
  })

  it('leaves full_name out when no name is given', async () => {
    signedOut()
    const calls = serveRegister(() => apiOk(session('customer', 'new-tok')))
    const user = userEvent.setup()
    renderApp('/signin')
    await openRegister(user)
    await user.type(screen.getByLabelText('Mobile number'), FAKE_PHONE.slice(1))
    await user.type(passwordField(), FAKE_PASSWORD)
    await user.click(screen.getByRole('button', { name: 'Create account' }))
    await waitFor(() => expect(calls).toHaveLength(1))
    expect(calls[0]).toEqual({ phone: '+250780000000', password: FAKE_PASSWORD })
  })

  it('refuses a password shorter than 8 characters without a request', async () => {
    signedOut()
    const calls = serveRegister(() => apiOk(session('customer')))
    const user = userEvent.setup()
    renderApp('/signin')
    await openRegister(user)
    await user.type(screen.getByLabelText('Mobile number'), FAKE_PHONE.slice(1))
    await user.type(passwordField(), 'short1')
    await user.click(screen.getByRole('button', { name: 'Create account' }))
    expect(await screen.findByText('Use at least 8 characters for your password.')).toBeInTheDocument()
    expect(passwordField()).toHaveFocus()
    expect(calls).toHaveLength(0)
  })

  it.each([
    ['password_too_short', 'Use at least 8 characters for your password.'],
    ['password_too_long', 'That password is too long. Use at most 72 characters (fewer if it has accents or symbols).'],
    ['password_is_phone', 'Do not use your phone number as your password.'],
    ['password_too_common', 'That password is too common and easy to guess. Choose another one.'],
  ])('%s is shown on the password field, which is cleared and focused', async (code, text) => {
    signedOut()
    serveRegister(() => apiError(422, code))
    const user = userEvent.setup()
    renderApp('/signin')
    await openRegister(user)
    await user.type(screen.getByLabelText('Mobile number'), FAKE_PHONE.slice(1))
    await user.type(passwordField(), FAKE_PASSWORD)
    await user.click(screen.getByRole('button', { name: 'Create account' }))
    expect(await screen.findByText(text)).toBeInTheDocument()
    expect(passwordField()).toHaveValue('')
    expect(passwordField()).toHaveFocus()
    expect(passwordField()).toHaveAccessibleDescription(new RegExp(text.slice(0, 20)))
  })

  it('phone_taken is shown on the phone field, which gets the focus', async () => {
    signedOut()
    serveRegister(() => apiError(409, 'phone_taken'))
    const user = userEvent.setup()
    renderApp('/signin')
    await openRegister(user)
    await user.type(screen.getByLabelText('Mobile number'), FAKE_PHONE.slice(1))
    await user.type(passwordField(), FAKE_PASSWORD)
    await user.click(screen.getByRole('button', { name: 'Create account' }))
    expect(await screen.findByText('An account with this number already exists. Sign in instead.')).toBeInTheDocument()
    expect(screen.getByLabelText('Mobile number')).toHaveFocus()
    expect(passwordField()).toHaveValue('')
  })

  it('can go back to sign-in', async () => {
    signedOut()
    const user = userEvent.setup()
    renderApp('/signin')
    await openRegister(user)
    await user.click(screen.getByRole('button', { name: 'Already have an account? Sign in' }))
    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in' })).toBeInTheDocument()
  })

  it('is translated (fr)', async () => {
    await setLanguage('fr')
    signedOut()
    const user = userEvent.setup()
    renderApp('/signin')
    await user.click(await screen.findByRole('button', { name: 'Nouveau ici ? Créer un compte' }))
    expect(await screen.findByText(/Au moins 8 caractères/)).toBeInTheDocument()
  })
})

describe('customer sign-in: otp_unavailable', () => {
  it('a 503 on the code request goes back to the password form with the message and stops offering codes', async () => {
    signedOut()
    serveConfig({ auth: { otp: true } })
    server.use(http.post('*/api/v1/auth/otp/request', () => apiError(503, 'otp_unavailable')))
    const user = userEvent.setup()
    renderApp('/signin')
    await user.click(await screen.findByRole('button', { name: 'Sign in with an SMS code instead' }))
    await user.type(await screen.findByLabelText('Mobile number'), FAKE_PHONE.slice(1))
    await user.click(screen.getByRole('button', { name: 'Send code' }))
    expect(await screen.findByText('Sign-in with an SMS code is not available. Sign in with your phone number and password.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Sign in with an SMS code instead' })).toBeNull()
    expect(screen.getByLabelText(/^Password$/, { selector: 'input' })).toBeInTheDocument()
  })

  it('the SMS form can go back to the password form', async () => {
    signedOut()
    serveConfig({ auth: { otp: true } })
    const user = userEvent.setup()
    renderApp('/signin')
    await user.click(await screen.findByRole('button', { name: 'Sign in with an SMS code instead' }))
    await user.click(await screen.findByRole('button', { name: 'Sign in with your password instead' }))
    expect(await screen.findByLabelText(/^Password$/, { selector: 'input' })).toBeInTheDocument()
  })
})
