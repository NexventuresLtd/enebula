import { describe, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router'
import { StationCard } from './StationCard'
import { CONNECTOR_STATUSES, type StationDto } from './stationTypes'
import { makeConnector, makeStation } from '../../test/stations'
import { setLanguage } from '../../i18n'

const MONDAY = new Date('2026-12-14T10:00:00Z')

function renderCard(station: StationDto, props: Partial<React.ComponentProps<typeof StationCard>> = {}) {
  return render(
    <MemoryRouter>
      <StationCard station={station} now={MONDAY} {...props} />
    </MemoryRouter>,
  )
}

describe('StationCard', () => {
  it('showsAllRequiredFields', () => {
    const station = makeStation({
      name: 'Dove Hotel Kigali',
      address: 'KG 7 Ave, Kigali',
      distance_m: 1234,
      operator: 'Dove Hotel',
      amenities: ['wifi', 'restaurant', 'Rooftop bar'],
      opening_hours: { '24h': true },
      is_open_now: true,
      connectors: [
        makeConnector({ type: 'CCS2', max_power_kw: 22, status: 'available', price_per_kwh: 350 }),
        makeConnector({ type: 'GBT_AC', max_power_kw: 7, status: 'charging', price_per_kwh: 350 }),
      ],
    })
    renderCard(station)

    const card = screen.getByRole('article', { name: 'Dove Hotel Kigali' })
    const c = within(card)
    expect(c.getByRole('heading', { name: 'Dove Hotel Kigali' })).toBeInTheDocument() // name (not a link: Details is its own button)
    expect(c.getByText('KG 7 Ave, Kigali')).toBeInTheDocument() // location
    expect(c.getByText('1.2 km away')).toBeInTheDocument() // distance
    expect(c.getByText('1 of 2 available')).toBeInTheDocument() // available connectors
    expect(c.getByText('CCS2 · GB/T AC')).toBeInTheDocument() // connector types
    expect(c.getByText(/Up to 22 kW/)).toBeInTheDocument() // max kW
    expect(c.getByText(/350 RWF\/kWh/)).toBeInTheDocument() // price per kWh
    expect(c.getByText('Open now')).toBeInTheDocument() // open now
    expect(c.getByText('Open 24 hours')).toBeInTheDocument() // hours
    expect(c.getByText('Wi-Fi')).toBeInTheDocument() // amenities (translated)
    expect(c.getByText('Restaurant')).toBeInTheDocument()
    expect(c.getByText('Rooftop bar')).toBeInTheDocument() // an unknown amenity is shown as given
    expect(c.getByText('Operated by Dove Hotel')).toBeInTheDocument() // operator
    expect(c.getByText('Available')).toHaveAttribute('data-status', 'available') // status, as text
    expect(c.getByText('Reservations are not available yet.')).toBeInTheDocument()
  })

  it('shows today\'s hours, "closed today" and "hours not provided"', () => {
    const { unmount } = renderCard(makeStation({ opening_hours: { mon: { open: '08:00', close: '22:00' } }, is_open_now: false }))
    expect(screen.getByText('Closed now')).toBeInTheDocument()
    expect(screen.getByText('Today 08:00–22:00')).toBeInTheDocument()
    unmount()
    const second = renderCard(makeStation({ opening_hours: { tue: { open: '08:00', close: '22:00' } }, is_open_now: false }))
    expect(screen.getByText('Closed today')).toBeInTheDocument()
    second.unmount()
    renderCard(makeStation({ opening_hours: null, is_open_now: null }))
    expect(screen.getByText('Opening hours not provided')).toBeInTheDocument()
    expect(screen.queryByText(/open now|closed now/i)).toBeNull()
  })

  it('has no distance line without a location', () => {
    renderCard(makeStation())
    expect(screen.queryByText(/away/)).toBeNull()
  })

  it('shows a price range, or "not available" when no tariff applies', () => {
    const { unmount } = renderCard(makeStation({ connectors: [makeConnector({ price_per_kwh: 350 }), makeConnector({ price_per_kwh: 400 })] }))
    expect(screen.getByText(/350–400 RWF\/kWh/)).toBeInTheDocument()
    unmount()
    renderCard(makeStation({ connectors: [makeConnector({ price_per_kwh: null })] }))
    expect(screen.getByText(/Price not available/)).toBeInTheDocument()
  })

  it('shows the simulated badge only when a connector is simulated', () => {
    const { unmount } = renderCard(makeStation({ connectors: [makeConnector({ simulated: true }), makeConnector()] }))
    expect(screen.getByText('Simulated')).toBeInTheDocument()
    unmount()
    renderCard(makeStation({ connectors: [makeConnector()] }))
    expect(screen.queryByText('Simulated')).toBeNull()
  })

  it('omits the reservation note when reservations are available', () => {
    renderCard(makeStation({ reservation_available: true }))
    expect(screen.queryByText(/Reservations are not available/)).toBeNull()
  })

  it('shows "Live status unverified" when status_verified is false', () => {
    renderCard(makeStation({ status_verified: false, connectors: [makeConnector({ status: 'offline' })] }))
    expect(screen.getByText('Live status unverified')).toHaveAttribute('data-status', 'unverified')
    expect(screen.queryByText('Available')).toBeNull()
  })

  it('a station that claims to be verified-available but is not verified is never "Available"', () => {
    renderCard(makeStation({ status_verified: false, connectors: [makeConnector({ status: 'available' })] }))
    expect(screen.queryByText('Available')).toBeNull()
    expect(screen.getByText('Live status unverified')).toBeInTheDocument()
  })

  it('neverShowsAvailableForOffline', () => {
    renderCard(makeStation({ connectors: [makeConnector({ status: 'offline' }), makeConnector({ status: 'offline' })], status_verified: true }))
    expect(screen.queryByText('Available')).toBeNull()
    expect(document.querySelector('[data-status="available"]')).toBeNull()
    expect(screen.getByText('Offline')).toBeInTheDocument()
    expect(screen.getByText('0 of 2 available')).toBeInTheDocument()
  })

  it.each(CONNECTOR_STATUSES.filter((s) => s !== 'available'))('never shows "Available" for status %s', (status) => {
    // The API's own count lies on purpose: the card must not believe it.
    renderCard(makeStation({ connectors: [makeConnector({ status }), makeConnector({ status })], available_connectors: 2 }))
    expect(screen.queryByText('Available')).toBeNull()
    expect(screen.queryByText(/^Available$/i)).toBeNull()
    expect(document.querySelector('[data-status="available"]')).toBeNull()
    expect(screen.getByText('0 of 2 available')).toBeInTheDocument()
  })

  it('every status has its own label, with an icon beside the text', () => {
    const labels: Record<string, string> = {
      occupied: 'In use',
      charging: 'In use',
      preparing: 'In use',
      finishing: 'In use',
      reserved: 'Reserved',
      offline: 'Offline',
      faulted: 'Fault',
      unavailable: 'Unavailable',
    }
    for (const [status, label] of Object.entries(labels)) {
      const { unmount } = renderCard(makeStation({ connectors: [makeConnector({ status: status as never })] }))
      const badge = screen.getByText(label)
      expect(badge.querySelector('svg')).not.toBeNull() // not colour alone
      unmount()
    }
  })

  it('links to the details, and Directions asks: our map or the device\'s maps app', async () => {
    const station = makeStation({ lat: -1.9441, lng: 30.0619, name: 'Dove Hotel Kigali' })
    renderCard(station)
    expect(screen.getByRole('link', { name: 'Details' })).toHaveAttribute('href', `/stations/${station.id}`)
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    await userEvent.click(screen.getByRole('button', { name: /Directions to Dove Hotel Kigali/ }))
    expect(screen.getByRole('dialog', { name: 'How do you want directions?' })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: /Open in my maps app/ }))
    expect(open).toHaveBeenCalledWith('https://www.google.com/maps/dir/?api=1&destination=-1.9441,30.0619', '_blank', 'noopener,noreferrer')
    expect(screen.getByRole('link', { name: 'Open in maps app' })).toHaveAttribute('href', expect.stringMatching(/^geo:-1\.9441,30\.0619\?q=/))
  })

  it('compact: keeps status, availability, power and price; drops hours, amenities and operator', () => {
    renderCard(makeStation(), { variant: 'compact' })
    expect(screen.getByText('1 of 1 available')).toBeInTheDocument()
    expect(screen.queryByText('Open 24 hours')).toBeNull()
    expect(screen.queryByText('Wi-Fi')).toBeNull()
    expect(screen.queryByText(/Operated by/)).toBeNull()
    expect(screen.queryByText(/Reservations are not available/)).toBeNull()
  })

  it('marks the selected card', () => {
    renderCard(makeStation(), { selected: true })
    expect(screen.getByRole('article')).toHaveAttribute('aria-current', 'true')
  })

  it('"Show on map" calls back with the station id', async () => {
    const calls: string[] = []
    const station = makeStation()
    renderCard(station, { onShowOnMap: (id) => calls.push(id) })
    screen.getByRole('button', { name: 'Show on map' }).click()
    expect(calls).toEqual([station.id])
  })

  it.each([
    ['rw', 'Kiraboneka', '1 muri 1 biraboneka', /350 RWF\/kWh/],
    ['fr', 'Disponible', '1 sur 1 disponibles', /350 RWF\/kWh/],
  ])('speaks %s: status, availability and units', async (lng, status, count, price) => {
    await setLanguage(lng as 'rw' | 'fr')
    renderCard(makeStation({ distance_m: 1234 }))
    expect(screen.getByText(status)).toBeInTheDocument()
    expect(screen.getByText(count)).toBeInTheDocument()
    expect(screen.getByText(price)).toBeInTheDocument()
    expect(screen.getByText(/1,2 km/)).toBeInTheDocument() // decimal comma in rw and fr
  })
})
