import { describe, expect, it } from 'vitest'
import { act, screen, waitFor } from '@testing-library/react'
import { http } from 'msw'
import { renderApp, signInAs } from '../test/render'
import { apiOk, server } from '../test/server'
import { makeSession, makeWallet } from '../test/customer'
import { logout } from '../lib/api'
import { useAuth } from './auth.store'
import { session } from '../test/fixtures'

describe('the query cache does not outlive the person who signed in', () => {
  it('after sign-out and another person signing in, the wallet is not the first one\'s, not even for a render', async () => {
    let who = 'first'
    server.use(
      http.get('*/api/v1/wallet', () => apiOk(makeWallet({ balance: { total: who === 'first' ? 11_111 : 22_222, held: 0, available: who === 'first' ? 11_111 : 22_222 } }))),
      http.get('*/api/v1/wallet/ledger', () => apiOk([], { total: 0, limit: 20, offset: 0 })),
      http.get('*/api/v1/charging/sessions', () => apiOk([makeSession({ station: { id: 's', name: who === 'first' ? 'First Station' : 'Second Station' }, state: 'completed', stoppable: false })], { total: 1, limit: 20, offset: 0 })),
    )
    signInAs('customer')
    const { router } = renderApp('/wallet')
    expect(await screen.findByText('11,111')).toBeInTheDocument()

    const seen: string[] = []
    const observer = new MutationObserver(() => seen.push(document.body.textContent ?? ''))
    observer.observe(document.body, { childList: true, subtree: true, characterData: true })
    await act(async () => {
      await logout()
    })
    who = 'second'
    await act(async () => {
      useAuth.getState().setSession(session('customer', 'tok-2', { id: 'second-user' }))
      await router.navigate('/wallet')
    })
    expect(await screen.findByText('22,222')).toBeInTheDocument()
    observer.disconnect()
    expect(seen.some((t) => t.includes('11,111'))).toBe(false)

    await act(async () => {
      await router.navigate('/history')
    })
    expect(await screen.findByText('Second Station')).toBeInTheDocument()
    expect(screen.queryByText('First Station')).toBeNull()
    await waitFor(() => expect(useAuth.getState().user?.id).toBe('second-user'))
  })
})
