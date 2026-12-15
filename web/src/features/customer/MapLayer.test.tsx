import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http } from 'msw'
import L from 'leaflet'
import { renderApp, signedOut } from '../../test/render'
import { apiOk, server } from '../../test/server'
import { makeConnector, makeStation } from '../../test/stations'
import { setLanguage } from '../../i18n'
import { MAP_LAYER_KEY } from './mapLayers'
import type { StationDto } from './stationTypes'

afterEach(() => vi.unstubAllEnvs())

function serve(stations: StationDto[]) {
  server.use(http.get('*/api/v1/stations', () => apiOk(stations, { total: stations.length, limit: 50, offset: 0 })))
}

async function openMap() {
  signedOut()
  const view = renderApp('/')
  await waitFor(() => expect(document.querySelector('.leaflet-container')).not.toBeNull())
  return view
}

const radio = (name: string) => screen.getByRole('radio', { name })
const attribution = () => document.querySelector('.leaflet-control-attribution') as HTMLElement
const tileSrcs = () => Array.from(document.querySelectorAll<HTMLImageElement>('.leaflet-tile-pane img')).map((i) => i.src)
const tilesFrom = (host: RegExp) => waitFor(() => expect(tileSrcs().length).toBeGreaterThan(0)).then(() => tileSrcs().every((s) => host.test(s)))

describe('Map / Satellite switch', () => {
  it('starts on the map: OpenStreetMap tiles and credit, Map selected', async () => {
    serve([makeStation()])
    await openMap()
    expect(radio('Map')).toBeChecked()
    expect(radio('Satellite')).not.toBeChecked()
    expect(await tilesFrom(/^https:\/\/tile\.openstreetmap\.org\//)).toBe(true)
    expect(attribution()).toHaveTextContent('© OpenStreetMap contributors')
    expect(attribution()).not.toHaveTextContent('Esri')
    expect(localStorage.getItem(MAP_LAYER_KEY)).toBeNull() // nothing is stored until the person chooses
  })

  it('is a labelled group of two radio buttons', async () => {
    serve([makeStation()])
    await openMap()
    const group = screen.getByRole('group', { name: 'Map layer' })
    expect(within(group).getAllByRole('radio').map((r) => (r as HTMLInputElement).value)).toEqual(['map', 'satellite'])
  })

  it('switching to Satellite shows Esri imagery with a visible credit naming the providers, and drops the OpenStreetMap credit', async () => {
    serve([makeStation()])
    await openMap()
    await userEvent.click(radio('Satellite'))

    expect(radio('Satellite')).toBeChecked()
    expect(await tilesFrom(/^https:\/\/server\.arcgisonline\.com\/ArcGIS\/rest\/services\/World_Imagery\/MapServer\/tile\/\d+\/\d+\/\d+$/)).toBe(true)
    await waitFor(() => expect(attribution()).toHaveTextContent('Tiles © Esri — Source: Esri, Maxar, Earthstar Geographics, and the GIS User Community'))
    expect(attribution()).not.toHaveTextContent('OpenStreetMap')
    expect(attribution()).toHaveTextContent('Leaflet')
    const esri = within(attribution()).getByRole('link', { name: 'Esri' })
    expect(esri).toHaveAttribute('href', 'https://www.esri.com')
    expect(esri).toHaveAttribute('target', '_blank')
    expect(esri).toHaveAttribute('rel', 'noopener noreferrer')
  })

  it('switches back to the map and the OpenStreetMap credit returns', async () => {
    serve([makeStation()])
    await openMap()
    await userEvent.click(radio('Satellite'))
    await waitFor(() => expect(attribution()).toHaveTextContent('Esri'))
    await userEvent.click(radio('Map'))
    await waitFor(() => expect(attribution()).toHaveTextContent('© OpenStreetMap contributors'))
    expect(attribution()).not.toHaveTextContent('Esri')
    expect(await tilesFrom(/^https:\/\/tile\.openstreetmap\.org\//)).toBe(true)
  })

  it('remembers the choice in localStorage under ebc.map.layer and starts there next time', async () => {
    serve([makeStation()])
    const first = await openMap()
    await userEvent.click(radio('Satellite'))
    expect(localStorage.getItem('ebc.map.layer')).toBe('satellite')

    first.unmount()
    await openMap() // a new visit
    expect(radio('Satellite')).toBeChecked()
    expect(await tilesFrom(/^https:\/\/server\.arcgisonline\.com\//)).toBe(true)
    await waitFor(() => expect(attribution()).toHaveTextContent('Esri'))

    await userEvent.click(radio('Map'))
    expect(localStorage.getItem('ebc.map.layer')).toBe('map')
  })

  it('ignores a remembered value it does not know', async () => {
    localStorage.setItem(MAP_LAYER_KEY, 'hybrid')
    serve([makeStation()])
    await openMap()
    expect(radio('Map')).toBeChecked()
  })

  it('works with the keyboard: the arrow keys move between the two radio buttons', async () => {
    serve([makeStation()])
    await openMap()
    const user = userEvent.setup()
    radio('Map').focus()
    await user.keyboard('{ArrowRight}')
    expect(radio('Satellite')).toBeChecked()
    expect(radio('Satellite')).toHaveFocus()
    await user.keyboard('{ArrowLeft}')
    expect(radio('Map')).toBeChecked()
  })

  it('each segment is a 44 px target with a visible focus ring', async () => {
    serve([makeStation()])
    await openMap()
    for (const name of ['Map', 'Satellite']) {
      const label = radio(name).closest('label')!
      expect(label.className).toContain('min-h-11')
      expect(label.className).toContain('min-w-11')
      expect(label.className).toContain('has-[:focus-visible]:ring-2')
    }
  })

  it('does not touch the markers: none are moved, re-created or dropped by the switch', async () => {
    const setLatLng = vi.spyOn(L.Marker.prototype, 'setLatLng')
    const created = vi.spyOn(L.Marker.prototype as unknown as { initialize: () => void }, 'initialize')
    serve([
      makeStation({ name: 'A', lat: -1.8, lng: 29.9, connectors: [makeConnector({ status: 'available' })] }),
      makeStation({ name: 'B', lat: -2.0, lng: 30.1, connectors: [makeConnector({ status: 'offline' })] }),
    ])
    await openMap()
    await waitFor(() => expect(document.querySelectorAll('.ebc-marker').length).toBe(2))
    const before = Array.from(document.querySelectorAll('.ebc-marker'))
    setLatLng.mockClear()
    created.mockClear()

    await userEvent.click(radio('Satellite'))
    await waitFor(() => expect(attribution()).toHaveTextContent('Esri'))
    await userEvent.click(radio('Map'))
    await waitFor(() => expect(attribution()).toHaveTextContent('OpenStreetMap'))

    expect(setLatLng).not.toHaveBeenCalled()
    expect(created).not.toHaveBeenCalled()
    const after = Array.from(document.querySelectorAll('.ebc-marker'))
    expect(after).toHaveLength(2)
    expect(after.every((el, i) => el === before[i])).toBe(true) // the very same DOM nodes
  })

  describe('configuration', () => {
    it('takes the tile URL from VITE_SATELLITE_TILE_URL', async () => {
      vi.stubEnv('VITE_SATELLITE_TILE_URL', 'https://tiles.example.test/imagery/{z}/{y}/{x}.jpg')
      serve([makeStation()])
      await openMap()
      await userEvent.click(radio('Satellite'))
      expect(await tilesFrom(/^https:\/\/tiles\.example\.test\/imagery\/\d+\/\d+\/\d+\.jpg$/)).toBe(true)
    })

    it('ignores a tile URL that is not an https template', async () => {
      vi.spyOn(console, 'warn').mockImplementation(() => {})
      vi.stubEnv('VITE_SATELLITE_TILE_URL', 'http://insecure.example.test/{z}/{x}/{y}.png')
      serve([makeStation()])
      await openMap()
      await userEvent.click(radio('Satellite'))
      expect(await tilesFrom(/^https:\/\/server\.arcgisonline\.com\//)).toBe(true)
    })

    it('shows VITE_SATELLITE_ATTRIBUTION as plain text instead of the built-in credit', async () => {
      vi.stubEnv('VITE_SATELLITE_ATTRIBUTION', 'Imagery © Example Co <img src=x onerror=alert(1)>')
      serve([makeStation()])
      await openMap()
      await userEvent.click(radio('Satellite'))
      await waitFor(() => expect(attribution()).toHaveTextContent('Imagery © Example Co <img src=x onerror=alert(1)>'))
      expect(attribution().querySelector('img')).toBeNull() // text, not markup
      expect(attribution()).not.toHaveTextContent('Esri')
    })
  })

  describe('languages', () => {
    it.each([
      ['fr', 'Fond de carte', 'Plan', 'Satellite', 'Tuiles © Esri — Source : Esri, Maxar, Earthstar Geographics et la communauté des utilisateurs SIG'],
      ['rw', 'Ubwoko bw’ikarita', 'Ikarita', 'Satelite', 'Amashusho © Esri — Inkomoko: Esri, Maxar, Earthstar Geographics n’abakoresha GIS (GIS User Community)'],
    ] as const)('%s: labels and the credit are translated, the providers keep their names', async (lng, legend, map, satellite, credit) => {
      await setLanguage(lng)
      serve([makeStation()])
      await openMap()
      expect(screen.getByRole('group', { name: legend })).toBeInTheDocument()
      expect(radio(map)).toBeChecked()
      await userEvent.click(radio(satellite))
      await waitFor(() => expect(attribution()).toHaveTextContent(credit))
      expect(attribution()).toHaveTextContent('Maxar')
      expect(attribution()).toHaveTextContent('Earthstar Geographics')
    })

    it('keeps the layer when the language changes', async () => {
      serve([makeStation()])
      await openMap()
      await userEvent.click(radio('Satellite'))
      await act(async () => {
        await setLanguage('fr')
      })
      await waitFor(() => expect(radio('Satellite')).toBeChecked())
      await waitFor(() => expect(attribution()).toHaveTextContent('Tuiles © Esri'))
    })
  })
})

describe('tiles that fail to load', () => {
  /** Leaflet reports a failed tile image as a `tileerror` on its layer: the tile's own error event. */
  async function failTiles(n: number) {
    await waitFor(() => expect(document.querySelectorAll('.leaflet-tile-pane img').length).toBeGreaterThan(0))
    const tile = document.querySelector('.leaflet-tile-pane img') as HTMLImageElement
    for (let i = 0; i < n; i++) await act(async () => void tile.dispatchEvent(new Event('error')))
  }
  const notice = () => document.querySelector('[role="status"][aria-live="polite"]') as HTMLElement

  it('says nothing for one or two failed tiles, and speaks after three, politely', async () => {
    serve([makeStation()])
    await openMap()
    await userEvent.click(radio('Satellite'))
    await waitFor(() => expect(attribution()).toHaveTextContent('Esri'))
    await failTiles(2)
    expect(screen.queryByText('Satellite images could not be loaded.')).toBeNull()
    await failTiles(1)
    const text = await screen.findByText('Satellite images could not be loaded.')
    expect(notice()).toContainElement(text) // inside the polite live region, which is always present
    expect(notice()).toHaveAttribute('role', 'status')
  })

  it('offers "Use the standard map" (a 44 px button) that switches back, and nothing switches by itself', async () => {
    serve([makeStation()])
    await openMap()
    await userEvent.click(radio('Satellite'))
    await waitFor(() => expect(attribution()).toHaveTextContent('Esri'))
    await failTiles(5)
    const button = await screen.findByRole('button', { name: 'Use the standard map' })
    expect(button.className).toContain('min-h-11')
    // no automatic revert: still on satellite, with the notice showing
    expect(radio('Satellite')).toBeChecked()
    expect(localStorage.getItem(MAP_LAYER_KEY)).toBe('satellite')

    await userEvent.click(button)
    expect(radio('Map')).toBeChecked()
    expect(radio('Map')).toHaveFocus() // the button is gone; focus did not fall to the page
    expect(localStorage.getItem(MAP_LAYER_KEY)).toBe('map')
    expect(screen.queryByText('Satellite images could not be loaded.')).toBeNull()
    await waitFor(() => expect(attribution()).toHaveTextContent('© OpenStreetMap contributors'))
  })

  it('the count belongs to one layer session: choosing a layer starts it again', async () => {
    serve([makeStation()])
    await openMap()
    await userEvent.click(radio('Satellite'))
    await waitFor(() => expect(attribution()).toHaveTextContent('Esri'))
    await failTiles(2)
    await userEvent.click(radio('Map'))
    await waitFor(() => expect(attribution()).toHaveTextContent('OpenStreetMap'))
    await failTiles(2)
    expect(screen.queryByText(/images could not be loaded/)).toBeNull() // 2 + 2 are not 3 in one session
    await userEvent.click(radio('Satellite'))
    await waitFor(() => expect(attribution()).toHaveTextContent('Esri'))
    await failTiles(2)
    expect(screen.queryByText(/images could not be loaded/)).toBeNull() // back on satellite: counted from zero
    await failTiles(1)
    expect(await screen.findByText('Satellite images could not be loaded.')).toBeInTheDocument()
  })

  it('the standard map gets the same mechanism with its own wording and no button to switch', async () => {
    serve([makeStation()])
    await openMap()
    await failTiles(2)
    expect(screen.queryByText(/images could not be loaded/)).toBeNull()
    await failTiles(1)
    expect(await screen.findByText('Map images could not be loaded.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Use the standard map' })).toBeNull()
    expect(radio('Map')).toBeChecked()
  })

  it.each([
    ['fr', 'Satellite', 'Les images satellite n’ont pas pu être chargées.', 'Utiliser le plan standard'],
    ['rw', 'Satelite', 'Amashusho ya satelite ntiyashoboye gufungurwa.', 'Koresha ikarita isanzwe'],
  ] as const)('%s: the notice and the button are translated', async (lng, satellite, message, button) => {
    await setLanguage(lng)
    serve([makeStation()])
    await openMap()
    await userEvent.click(radio(satellite))
    await waitFor(() => expect(attribution()).toHaveTextContent('Esri'))
    await failTiles(3)
    expect(await screen.findByText(message)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: button })).toBeInTheDocument()
  })

  it('does not appear while tiles load fine', async () => {
    serve([makeStation()])
    await openMap()
    await userEvent.click(radio('Satellite'))
    await waitFor(() => expect(attribution()).toHaveTextContent('Esri'))
    expect(screen.queryByText(/images could not be loaded/)).toBeNull()
    expect(notice()).toBeEmptyDOMElement()
  })
})

describe('tile notice: reset and cap', () => {
  async function onSatellite() {
    serve([makeStation()])
    await openMap()
    await userEvent.click(radio('Satellite'))
    await waitFor(() => expect(attribution()).toHaveTextContent('Esri'))
    await waitFor(() => expect(document.querySelectorAll('.leaflet-tile-pane img').length).toBeGreaterThan(0))
    return document.querySelector('.leaflet-tile-pane img') as HTMLImageElement
  }

  it('a tile that loads clears the notice and the count starts again', async () => {
    const tile = await onSatellite()
    for (let i = 0; i < 3; i++) await act(async () => void tile.dispatchEvent(new Event('error')))
    expect(await screen.findByText('Satellite images could not be loaded.')).toBeInTheDocument()
    await act(async () => void tile.dispatchEvent(new Event('load')))
    await waitFor(() => expect(screen.queryByText('Satellite images could not be loaded.')).toBeNull())
    for (let i = 0; i < 2; i++) await act(async () => void tile.dispatchEvent(new Event('error')))
    expect(screen.queryByText('Satellite images could not be loaded.')).toBeNull() // 2 since the load, not 5
  })
})

describe('configuration warnings', () => {
  it('a bad VITE_SATELLITE_TILE_URL is reported once even though the map renders many times', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    vi.stubEnv('VITE_SATELLITE_TILE_URL', 'https://user:pw@tiles.render-once.example.test/{z}/{x}/{y}.png')
    serve([makeStation()])
    await openMap()
    await userEvent.click(radio('Satellite'))
    await waitFor(() => expect(attribution()).toHaveTextContent('Esri'))
    expect(await tilesFrom(/^https:\/\/server\.arcgisonline\.com\//)).toBe(true) // the default, not the URL with a password
    const user = userEvent.setup()
    await user.type(screen.getByRole('searchbox', { name: 'Search by name or address' }), 'abc') // re-renders the page
    await userEvent.click(radio('Map'))
    await userEvent.click(radio('Satellite'))
    const ours = warn.mock.calls.filter((c) => String(c[0]).includes('VITE_SATELLITE_TILE_URL'))
    expect(ours.length).toBe(1)
  })
})
