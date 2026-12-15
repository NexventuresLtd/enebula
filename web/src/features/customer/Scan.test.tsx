import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderApp } from '../../test/render'

const TOKEN = 'a'.repeat(43)
const stopTrack = vi.fn()

/** A camera that opens, and a browser reader that sees `texts` one after another. */
function fakeCamera(texts: string[], getUserMedia = vi.fn(async () => ({ getTracks: () => [{ stop: stopTrack }] }) as unknown as MediaStream)) {
  Object.defineProperty(navigator, 'mediaDevices', { configurable: true, value: { getUserMedia } })
  vi.spyOn(HTMLMediaElement.prototype, 'play').mockResolvedValue(undefined)
  let i = 0
  vi.stubGlobal(
    'BarcodeDetector',
    class {
      static getSupportedFormats = async () => ['qr_code']
      detect = async () => {
        const rawValue = texts[Math.min(i++, texts.length - 1)]
        return rawValue ? [{ rawValue }] : []
      }
    },
  )
  return getUserMedia
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  stopTrack.mockClear()
  Reflect.deleteProperty(navigator, 'mediaDevices')
})

describe('Scan', () => {
  it('asks for the camera only on a tap, opens the scanned charger and releases the camera', async () => {
    const getUserMedia = fakeCamera(['', `https://charge.enebularw.com/c/${TOKEN}`])
    const { router } = renderApp('/scan')
    const button = await screen.findByRole('button', { name: 'Open the camera' })
    expect(getUserMedia).not.toHaveBeenCalled()
    await userEvent.click(button)
    await waitFor(() => expect(router.state.location.pathname).toBe(`/c/${TOKEN}`))
    await waitFor(() => expect(stopTrack).toHaveBeenCalled())
  })

  it('says when a code is not one of ours and stays on the page', async () => {
    fakeCamera(['https://example.com/menu'])
    const { router } = renderApp('/scan')
    await userEvent.click(await screen.findByRole('button', { name: 'Open the camera' }))
    expect(await screen.findByText(/not an Enebula Charge code/)).toBeInTheDocument()
    expect(router.state.location.pathname).toBe('/scan')
    await userEvent.click(screen.getByRole('button', { name: 'Close the camera' }))
    expect(stopTrack).toHaveBeenCalled()
  })

  it('the keyboard follows the button that opens and closes the camera', async () => {
    fakeCamera([''])
    renderApp('/scan')
    await userEvent.click(await screen.findByRole('button', { name: 'Open the camera' }))
    const close = await screen.findByRole('button', { name: 'Close the camera' })
    expect(close).toHaveFocus()
    await userEvent.click(close)
    expect(screen.getByRole('button', { name: 'Open the camera' })).toHaveFocus()
  })

  it('a camera that opens after the page was hidden is closed at once', async () => {
    let answer = (_: MediaStream) => {}
    fakeCamera(
      [''],
      vi.fn(() => new Promise<MediaStream>((resolve) => (answer = resolve))),
    )
    renderApp('/scan')
    await userEvent.click(await screen.findByRole('button', { name: 'Open the camera' }))
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
    act(() => void document.dispatchEvent(new Event('visibilitychange')))
    hidden.mockRestore()
    answer({ getTracks: () => [{ stop: stopTrack }] } as unknown as MediaStream)
    await waitFor(() => expect(stopTrack).toHaveBeenCalled())
    expect(screen.getByRole('button', { name: 'Open the camera' })).toBeInTheDocument()
  })

  it('a camera that goes away while reading is reported', async () => {
    const track: { stop: () => void; onended?: () => void } = { stop: stopTrack }
    fakeCamera([''], vi.fn(async () => ({ getTracks: () => [track] }) as unknown as MediaStream))
    renderApp('/scan')
    await userEvent.click(await screen.findByRole('button', { name: 'Open the camera' }))
    await screen.findByRole('button', { name: 'Close the camera' })
    act(() => track.onended?.())
    expect(screen.getByText('The camera did not start')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument()
  })

  it('a blocked camera is explained, with a retry and the manual code', async () => {
    fakeCamera(
      [''],
      vi.fn(async () => {
        throw new DOMException('no', 'NotAllowedError')
      }),
    )
    renderApp('/scan')
    await userEvent.click(await screen.findByRole('button', { name: 'Open the camera' }))
    expect(await screen.findByText('The camera is blocked')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument()
  })

  it('without a camera the code can be typed; a wrong one is refused', async () => {
    const { router } = renderApp('/scan')
    await userEvent.click(await screen.findByRole('button', { name: 'Open the camera' }))
    expect(await screen.findByText('No camera to use here')).toBeInTheDocument()
    const field = screen.getByLabelText('Code or link from the sticker')
    await userEvent.type(field, 'DOVE-01')
    await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
    expect(screen.getByText(/does not look like a charger code/)).toBeInTheDocument()
    await userEvent.clear(field)
    await userEvent.type(field, TOKEN)
    await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
    await waitFor(() => expect(router.state.location.pathname).toBe(`/c/${TOKEN}`))
  })
})
