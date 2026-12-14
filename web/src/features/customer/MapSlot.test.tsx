import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MapSlot, type MapSlotProps } from './MapSlot'
import { setLanguage } from '../../i18n'

const props: Omit<MapSlotProps, 'load'> = {
  stations: [],
  center: { lat: -1.9441, lng: 30.0619 },
  selectedId: null,
  onSelect: () => {},
  fitToken: '',
}

const ready = () => ({ default: () => <div>MAP READY</div> })

describe('MapSlot: a map that fails to load does not blank the page', () => {
  it('a failed chunk load shows a translated message with Retry, and Retry imports the chunk again', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const load = vi.fn<MapSlotProps['load']>()
    load.mockRejectedValueOnce(new Error('Failed to fetch dynamically imported module'))
    load.mockResolvedValueOnce(ready() as never)
    render(<MapSlot {...props} load={load} />)

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The map could not be loaded.')
    expect(alert).toHaveTextContent('The list of stations still works.')
    expect(load).toHaveBeenCalledTimes(1)

    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByText('MAP READY')).toBeInTheDocument()
    expect(load).toHaveBeenCalledTimes(2) // a real second import, not the cached failure
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('a retry that fails again keeps the message and can be retried again', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const load = vi.fn<MapSlotProps['load']>()
    load.mockRejectedValue(new Error('offline'))
    render(<MapSlot {...props} load={load} />)
    await userEvent.click(await screen.findByRole('button', { name: 'Try again' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Try again' }))
    expect(load).toHaveBeenCalledTimes(3)
    expect(await screen.findByRole('alert')).toBeInTheDocument()
  })

  it('an error thrown while the map renders is caught too', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const load = vi.fn<MapSlotProps['load']>(async () => ({
      default: () => {
        throw new Error('Leaflet exploded')
      },
    }) as never)
    render(<MapSlot {...props} load={load} />)
    expect(await screen.findByRole('alert')).toHaveTextContent('The map could not be loaded.')
  })

  it('shows a skeleton while the chunk loads', async () => {
    let release!: () => void
    const load = vi.fn<MapSlotProps['load']>(() => new Promise((r) => (release = () => r(ready() as never))))
    render(<MapSlot {...props} load={load} />)
    expect(screen.getByRole('status')).toHaveAttribute('aria-busy', 'true')
    release()
    expect(await screen.findByText('MAP READY')).toBeInTheDocument()
  })

  it.each([
    ['fr', 'La carte n’a pas pu être chargée.'],
    ['rw', 'Ikarita ntiyashoboye gufungurwa.'],
  ] as const)('speaks %s', async (lng, text) => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    await setLanguage(lng)
    render(<MapSlot {...props} load={async () => Promise.reject(new Error('x'))} />)
    expect(await screen.findByRole('alert')).toHaveTextContent(text)
  })
})
