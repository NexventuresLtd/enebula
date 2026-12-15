import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderApp, signedOut } from '../test/render'
import i18n, { LANGUAGE_STORAGE_KEY, storedLanguage } from './index'

describe('language switcher', () => {
  it('defaults to English', () => {
    expect(storedLanguage()).toBe('en')
    expect(i18n.language).toBe('en')
  })

  it('switching persists the choice in localStorage and re-renders the page', async () => {
    signedOut()
    const user = userEvent.setup()
    renderApp('/terms')
    await screen.findByRole('heading', { level: 1, name: 'Terms & Conditions' })

    await user.selectOptions(screen.getByLabelText('Language'), 'fr')

    expect(await screen.findByRole('heading', { level: 1, name: 'Conditions générales' })).toBeInTheDocument()
    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBe('fr')
    expect(storedLanguage()).toBe('fr')
    expect(document.documentElement.lang).toBe('fr')

    await user.selectOptions(screen.getByLabelText('Langue'), 'rw')
    expect(await screen.findByRole('heading', { level: 1, name: "Amabwiriza n'Amasezerano" })).toBeInTheDocument()
    expect(localStorage.getItem(LANGUAGE_STORAGE_KEY)).toBe('rw')
  })

  it('ignores an unknown stored value', () => {
    localStorage.setItem(LANGUAGE_STORAGE_KEY, 'de')
    expect(storedLanguage()).toBe('en')
  })
})
