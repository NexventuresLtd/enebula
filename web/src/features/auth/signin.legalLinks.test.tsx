import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import { renderApp, signedOut } from '../../test/render'

describe('sign-in screens link to the legal pages', () => {
  it.each(['/signin', '/staff/signin'])('%s links to Terms and Privacy', async (path) => {
    signedOut()
    renderApp(path)
    await screen.findByRole('heading', { level: 1 })
    const terms = screen.getAllByRole('link', { name: 'Terms & Conditions' })
    const privacy = screen.getAllByRole('link', { name: 'Privacy Policy' })
    expect(terms.length).toBeGreaterThanOrEqual(1)
    expect(privacy.length).toBeGreaterThanOrEqual(1)
    for (const a of terms) expect(a).toHaveAttribute('href', '/terms')
    for (const a of privacy) expect(a).toHaveAttribute('href', '/privacy')
    // the footer navigation carries both
    const legalNav = screen.getByRole('navigation', { name: 'Legal' })
    expect(within(legalNav).getByRole('link', { name: 'Terms & Conditions' })).toHaveAttribute('href', '/terms')
    expect(within(legalNav).getByRole('link', { name: 'Privacy Policy' })).toHaveAttribute('href', '/privacy')
  })
})
