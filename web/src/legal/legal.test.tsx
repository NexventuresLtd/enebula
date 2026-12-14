import { describe, expect, it } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import { renderApp, signedOut } from '../test/render'
import { setLanguage, type Language } from '../i18n'
import { LEGAL_LAST_UPDATED } from './meta'
import en from '../i18n/en.json'
import rw from '../i18n/rw.json'
import fr from '../i18n/fr.json'

const CATALOGUES = { en, rw, fr } as const

describe('legal pages are public and translated', () => {
  it('LEGAL_LAST_UPDATED is 2026-12-14', () => {
    expect(LEGAL_LAST_UPDATED).toBe('2026-12-14')
  })

  it.each([
    ['en', '/terms', 'terms'],
    ['rw', '/terms', 'terms'],
    ['fr', '/terms', 'terms'],
    ['en', '/privacy', 'privacy'],
    ['rw', '/privacy', 'privacy'],
    ['fr', '/privacy', 'privacy'],
  ] as const)('%s %s renders without signing in, with the last-updated date and draft notice', async (lng, path, doc) => {
    await setLanguage(lng as Language)
    signedOut()
    const { router } = renderApp(path)
    const cat = CATALOGUES[lng]

    expect(await screen.findByRole('heading', { level: 1, name: cat.legal[doc].title })).toBeInTheDocument()
    expect(router.state.location.pathname).toBe(path) // not redirected to sign-in

    const time = document.querySelector(`time[datetime="${LEGAL_LAST_UPDATED}"]`)
    expect(time).not.toBeNull()
    expect(time!.textContent).toMatch(/2026/)
    expect(time!.textContent).toContain(cat.legal.lastUpdated.split('{{')[0]!.trim())

    expect(screen.getByRole('note')).toHaveTextContent(cat.legal.draftNotice)
    // every section heading is rendered
    for (const s of Object.values(cat.legal[doc].sections)) {
      expect(screen.getByRole('heading', { level: 2, name: s.title })).toBeInTheDocument()
    }
    expect(document.documentElement.lang).toBe(lng)
  })

  it('renders while the session is still being restored (no auth needed)', async () => {
    // status "unknown" and the refresh answers 401: the page shows anyway
    renderApp('/privacy')
    expect(await screen.findByRole('heading', { level: 1, name: 'Privacy Policy' })).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('link', { name: 'Terms & Conditions' })).toHaveAttribute('href', '/terms'))
  })
})
