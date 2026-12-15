import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signedOut } from '../../test/render'
import { server, apiOk, serveConfig } from '../../test/server'
import { session } from '../../test/fixtures'
import { makeConnector, makeStation } from '../../test/stations'
import { makeWallet } from '../../test/customer'
import { setLanguage } from '../../i18n'

const NEXT = encodeURIComponent('/charge/conn-1?qr=tok-1')

function serveSignIn() {
  serveConfig({ auth: { otp: true } })
  const connector = makeConnector({ id: 'conn-1' })
  const station = makeStation({ connectors: [connector] })
  server.use(
    http.post('*/api/v1/auth/otp/request', () => apiOk({ sent: true, expires_in: 300 })),
    http.post('*/api/v1/auth/otp/verify', () => apiOk(session('customer', 'fresh'))),
    http.get('*/api/v1/qr/tok-1', () => apiOk({ kind: 'connector', connector, station })),
    http.get('*/api/v1/wallet', () => apiOk(makeWallet())),
    http.get(`*/api/v1/stations/${station.id}`, () => apiOk(station)),
  )
}

describe('SignIn.otpFlow from a QR sticker', () => {
  it('says why sign-in is needed, and after the code lands on the same charge page with the sticker token intact', async () => {
    signedOut()
    serveSignIn()
    const user = userEvent.setup()
    const { router } = renderApp(`/signin?next=${NEXT}`)
    expect(await screen.findByText('Sign in to start charging.')).toBeInTheDocument()
    await user.click(await screen.findByRole('button', { name: 'Sign in with an SMS code instead' }))
    await user.clear(await screen.findByLabelText('Mobile number'))
    await user.type(screen.getByLabelText('Mobile number'), '0788123456')
    await user.click(screen.getByRole('button', { name: 'Send code' }))
    await user.type(await screen.findByLabelText('6-digit code'), '123456')
    await user.click(screen.getByRole('button', { name: 'Verify and sign in' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/charge/conn-1'))
    expect(router.state.location.search).toBe('?qr=tok-1')
  })

  it('says nothing about charging when sign-in was not asked for by a charge link', async () => {
    signedOut()
    renderApp('/signin?next=%2Fhistory')
    await screen.findByRole('heading', { level: 1, name: 'Sign in' })
    expect(screen.queryByText('Sign in to start charging.')).toBeNull()
  })

  it('is translated', async () => {
    await setLanguage('fr')
    signedOut()
    renderApp(`/signin?next=${NEXT}`)
    expect(await screen.findByText('Connectez-vous pour démarrer une recharge.')).toBeInTheDocument()
  })
})
