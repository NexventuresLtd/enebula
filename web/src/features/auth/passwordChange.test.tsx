import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signInAs, signedOut } from '../../test/render'
import { server, apiError, apiOk } from '../../test/server'
import { session } from '../../test/fixtures'
import { makeWallet, serveWallet } from '../../test/customer'
import { useAuth } from '../../app/auth.store'

// Obviously fake passwords: only ever used against the mock API.
const TEMP = 'fake-temp-0000'
const NEW = 'fake-new-pass-1'

const temp = () => screen.getByLabelText('Temporary password', { selector: 'input' })
const fresh = () => screen.getByLabelText('Choose a password', { selector: 'input' })
const again = () => screen.getByLabelText('Repeat the new password', { selector: 'input' })

function servePassword(reply: (body: Record<string, string>) => Response) {
  const calls: Record<string, string>[] = []
  server.use(
    http.post('*/api/v1/auth/password', async ({ request }) => {
      calls.push((await request.json()) as Record<string, string>)
      return reply(calls[calls.length - 1]!)
    }),
  )
  return calls
}

async function fill(user: ReturnType<typeof userEvent.setup>, t = TEMP, n = NEW, a = NEW) {
  await user.type(temp(), t)
  await user.type(fresh(), n)
  await user.type(again(), a)
}

describe('forced password change (must_change_password)', () => {
  it('sign-in with a temporary password leads to the full-screen change page, then on to the original destination', async () => {
    signedOut()
    server.use(http.post('*/api/v1/auth/login', () => apiOk(session('customer', 'tmp', { must_change_password: true }))))
    const calls = servePassword(() => apiOk(session('customer', 'after', { must_change_password: false })))
    serveWallet(makeWallet())
    const user = userEvent.setup()
    const { router } = renderApp('/signin?next=%2Fwallet')
    await user.type(await screen.findByLabelText('Mobile number'), '780000000')
    await user.type(screen.getByLabelText('Password', { selector: 'input' }), TEMP)
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByRole('heading', { level: 1, name: 'Choose a new password' })).toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/password/change')
    expect(router.state.location.search).toBe('?next=%2Fwallet')
    // full screen: no tab bar, but Terms and Privacy stay linked
    expect(screen.queryByRole('navigation', { name: 'Customer' })).toBeNull()
    expect(screen.getAllByRole('link', { name: 'Privacy Policy' })[0]).toHaveAttribute('href', '/privacy')
    // every password field has the show/hide button
    expect(screen.getAllByRole('button', { name: 'Show password' })).toHaveLength(3)
    expect(temp()).toHaveAttribute('autocomplete', 'current-password')
    expect(fresh()).toHaveAttribute('autocomplete', 'new-password')
    expect(screen.getByText(/At least 8 characters \(at most 72\)/)).toBeInTheDocument()

    await fill(user)
    await user.click(screen.getByRole('button', { name: 'Save password' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/wallet'))
    expect(calls).toEqual([{ current_password: TEMP, new_password: NEW }])
    expect(useAuth.getState().accessToken).toBe('after')
    expect(useAuth.getState().user?.must_change_password).toBe(false)
  })

  it('every area leads there first: a customer page, the map and the sign-in page', async () => {
    signInAs('customer', [], { must_change_password: true })
    const { router } = renderApp('/history')
    await screen.findByRole('heading', { level: 1, name: 'Choose a new password' })
    expect(router.state.location.pathname + router.state.location.search).toBe('/password/change?next=%2Fhistory')
    await router.navigate('/')
    await waitFor(() => expect(router.state.location.pathname).toBe('/password/change'))
    await router.navigate('/signin')
    await waitFor(() => expect(router.state.location.pathname).toBe('/password/change'))
    expect(router.state.location.search).toBe('')
  })

  it('the legal pages stay readable', async () => {
    signInAs('customer', [], { must_change_password: true })
    const { router } = renderApp('/privacy')
    expect(await screen.findByRole('heading', { level: 1, name: 'Privacy Policy' })).toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/privacy')
  })

  it('a 403 password_change_required from any API call sends the person there', async () => {
    signInAs('customer')
    server.use(http.get('*/api/v1/wallet', () => apiError(403, 'password_change_required', 'x')))
    const { router } = renderApp('/wallet')
    expect(await screen.findByRole('heading', { level: 1, name: 'Choose a new password' })).toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/password/change')
    expect(router.state.location.search).toBe('?next=%2Fwallet')
    expect(useAuth.getState().user?.must_change_password).toBe(true)
  })

  it('a wrong temporary password is shown on that field, which is cleared and focused', async () => {
    signInAs('customer', [], { must_change_password: true })
    servePassword(() => apiError(401, 'invalid_current_password'))
    const user = userEvent.setup()
    const { router } = renderApp('/password/change')
    await screen.findByRole('heading', { level: 1, name: 'Choose a new password' })
    await fill(user)
    await user.click(screen.getByRole('button', { name: 'Save password' }))
    expect(await screen.findByText('The current password is not correct.')).toBeInTheDocument()
    expect(temp()).toHaveValue('')
    expect(temp()).toHaveFocus()
    expect(router.state.location.pathname).toBe('/password/change')
  })

  it('a policy refusal is shown on the new password field, which is cleared and focused', async () => {
    signInAs('customer', [], { must_change_password: true })
    servePassword(() => apiError(422, 'password_too_common'))
    const user = userEvent.setup()
    renderApp('/password/change')
    await screen.findByRole('heading', { level: 1, name: 'Choose a new password' })
    await fill(user)
    await user.click(screen.getByRole('button', { name: 'Save password' }))
    expect(await screen.findByText('That password is too common and easy to guess. Choose another one.')).toBeInTheDocument()
    expect(fresh()).toHaveValue('')
    expect(again()).toHaveValue('')
    expect(fresh()).toHaveFocus()
  })

  it('refuses two different new passwords, and an empty or short one, without a request', async () => {
    signInAs('customer', [], { must_change_password: true })
    const calls = servePassword(() => apiOk(session('customer')))
    const user = userEvent.setup()
    renderApp('/password/change')
    await screen.findByRole('heading', { level: 1, name: 'Choose a new password' })
    await user.click(screen.getByRole('button', { name: 'Save password' }))
    expect(await screen.findByText('Enter your current password.')).toBeInTheDocument()
    await user.type(temp(), TEMP)
    await user.click(screen.getByRole('button', { name: 'Save password' }))
    expect(await screen.findByText('Choose a password.')).toBeInTheDocument()
    await user.type(fresh(), 'short')
    await user.click(screen.getByRole('button', { name: 'Save password' }))
    expect(await screen.findByText('Use at least 8 characters for your password.')).toBeInTheDocument()
    await user.clear(fresh())
    await user.type(fresh(), NEW)
    await user.type(again(), NEW + 'x')
    await user.click(screen.getByRole('button', { name: 'Save password' }))
    expect(await screen.findByText('The two passwords are not the same.')).toBeInTheDocument()
    expect(calls).toHaveLength(0)
  })

  it('an account that has nothing to change is sent on', async () => {
    signInAs('customer')
    const { router } = renderApp('/password/change?next=%2Fhistory')
    await waitFor(() => expect(router.state.location.pathname).toBe('/history'))
  })

  it('an anonymous visitor is sent to sign-in', async () => {
    signedOut()
    const { router } = renderApp('/password/change')
    await waitFor(() => expect(router.state.location.pathname).toBe('/signin'))
    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in' })).toBeInTheDocument()
  })
})
