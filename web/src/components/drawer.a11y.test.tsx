import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderApp, signInAs } from '../test/render'

describe('mobile sidebar drawer', () => {
  it('moves focus into the drawer when opened, closes on Escape and restores focus to the menu button', async () => {
    signInAs('enebula_admin', ['chargers:read'])
    const user = userEvent.setup()
    renderApp('/admin')
    const menu = await screen.findByRole('button', { name: 'Open menu' })
    await user.click(menu)
    const drawer = screen.getByRole('dialog', { name: 'Admin' })
    expect(drawer).toHaveAttribute('aria-modal', 'true')
    expect(drawer.contains(document.activeElement)).toBe(true)
    expect(within(drawer).getByRole('link', { name: 'Dashboard' })).toBeInTheDocument()
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('dialog', { name: 'Admin' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Open menu' })).toHaveFocus()
  })
})
