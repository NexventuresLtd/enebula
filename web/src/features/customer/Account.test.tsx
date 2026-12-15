import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import { renderApp, signInAs } from '../../test/render'
import { setLanguage } from '../../i18n'

describe('Account', () => {
  it('shows who is signed in (phone masked) and the links to the wallet PIN, the wallet, the charging history, Terms and Privacy', async () => {
    signInAs('customer')
    renderApp('/account')
    expect(await screen.findByRole('heading', { level: 1, name: 'Account' })).toBeInTheDocument()
    expect(screen.getByText('Amina K.')).toBeInTheDocument()
    expect(screen.getByText('+25078*****56')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Wallet PIN' })).toHaveAttribute('href', '/wallet/pin')
    expect(screen.getByRole('link', { name: 'Wallet and top-up' })).toHaveAttribute('href', '/wallet')
    expect(screen.getByRole('link', { name: 'Charging history and receipts' })).toHaveAttribute('href', '/history')
    expect(screen.getByRole('link', { name: 'Terms & Conditions' })).toHaveAttribute('href', '/terms')
    expect(screen.getByRole('link', { name: 'Privacy Policy' })).toHaveAttribute('href', '/privacy')
    expect(screen.getByRole('button', { name: 'Sign out' })).toBeInTheDocument()
  })

  it('never shows the full phone number', async () => {
    signInAs('customer')
    renderApp('/account')
    await screen.findByRole('heading', { level: 1, name: 'Account' })
    expect(document.body.textContent).not.toContain('+250788123456')
  })

  it('is translated', async () => {
    await setLanguage('fr')
    signInAs('customer')
    renderApp('/account')
    expect(await screen.findByRole('link', { name: 'Code PIN du portefeuille' })).toHaveAttribute('href', '/wallet/pin')
  })
})
