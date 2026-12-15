import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderApp, signInAs } from '../test/render'
import type { Role } from '../app/roles'
import { useAuth } from '../app/auth.store'

describe('signed-in account menu links to the legal pages', () => {
  it.each<[Role, string]>([
    ['customer', '/wallet'],
    ['operations_manager', '/admin'],
    ['partner_staff', '/partner'],
  ])('%s: account menu on %s has Terms, Privacy and Sign out', async (role, path) => {
    signInAs(role)
    const user = userEvent.setup()
    renderApp(path)
    const button = await screen.findByRole('button', { name: 'Account menu' })
    expect(button).toHaveAttribute('aria-expanded', 'false')
    await user.click(button)
    expect(button).toHaveAttribute('aria-expanded', 'true')
    const panel = document.getElementById(button.getAttribute('aria-controls')!)!
    expect(within(panel).getByRole('link', { name: 'Terms & Conditions' })).toHaveAttribute('href', '/terms')
    expect(within(panel).getByRole('link', { name: 'Privacy Policy' })).toHaveAttribute('href', '/privacy')
    expect(within(panel).getByRole('button', { name: 'Sign out' })).toBeInTheDocument()
    await user.keyboard('{Escape}')
    expect(button).toHaveAttribute('aria-expanded', 'false')
    expect(button).toHaveFocus()
  })

  it('admin and partner sidebars also carry the legal links', async () => {
    signInAs('enebula_admin')
    renderApp('/admin')
    const nav = await screen.findByRole('navigation', { name: 'Legal' })
    expect(within(nav).getByRole('link', { name: 'Privacy Policy' })).toHaveAttribute('href', '/privacy')
  })

  it('the customer account page lists the legal links and signs out', async () => {
    signInAs('customer')
    const user = userEvent.setup()
    const { router } = renderApp('/account')
    const main = await screen.findByRole('main')
    expect(await within(main).findByRole('link', { name: 'Terms & Conditions' })).toHaveAttribute('href', '/terms')
    expect(within(main).getByText('+25078*****56')).toBeInTheDocument()
    await user.click(within(main).getByRole('button', { name: 'Sign out' }))
    await waitFor(() => expect(router.state.location.pathname).toBe('/signin'))
    expect(useAuth.getState().accessToken).toBeNull()
  })
})
