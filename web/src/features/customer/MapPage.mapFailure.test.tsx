import { describe, expect, it, vi } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import { renderApp, signedOut } from '../../test/render'
import { apiOk, server } from '../../test/server'
import { makeStation } from '../../test/stations'

// The map chunk cannot be loaded (offline, or a stale deploy removed it).
vi.mock('./StationMap', () => {
  throw new Error('Failed to fetch dynamically imported module')
})

describe('MapPage: the map chunk fails to load', () => {
  it('the page does not blank: a message with Try again replaces the map and the list stays usable', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    signedOut()
    server.use(http.get('*/api/v1/stations', () => apiOk([makeStation({ name: 'Dove Hotel Kigali' })], { total: 1, limit: 50, offset: 0 })))
    renderApp('/')

    const message = await screen.findByText('The map could not be loaded.')
    expect(message.closest('[role="alert"]')).toHaveTextContent('The list of stations still works.')
    // the list, the search and the filters are all still there
    const list = screen.getByRole('region', { name: 'Stations' })
    expect(await within(list).findByRole('heading', { name: 'Dove Hotel Kigali' })).toBeInTheDocument()
    expect(screen.getByRole('searchbox', { name: 'Search by name or address' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Filters' })).toBeInTheDocument()

    // Try again asks for the chunk again (it still fails here, and the page is still fine)
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByText('The map could not be loaded.')).toBeInTheDocument()
    expect(within(list).getByRole('heading', { name: 'Dove Hotel Kigali' })).toBeInTheDocument()
  })
})
