import { describe, expect, it, vi } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiOk, server } from '../../test/server'
import { ALL_PERMS } from '../../test/admin'
import * as download from '../../lib/download'

describe('Stations', () => {
  it('qrStickerDownload: issuing a sticker warns that old ones stop working, then downloads the PNG', async () => {
    let issued = 0
    server.use(
      http.get('*/api/v1/admin/stations', () => apiOk([{ id: 'st-1', organization_id: 'o', name: 'Dove Station', address: 'KN 3 Ave', lat: 0, lng: 0, enabled: true }], { total: 1 })),
      http.get('*/api/v1/admin/organizations', () => apiOk([], { total: 0 })),
      http.post('*/api/v1/admin/stations/st-1/qr', () => {
        issued++
        return new HttpResponse(new Uint8Array([137, 80, 78, 71]), { headers: { 'Content-Type': 'image/png' } })
      }),
    )
    const save = vi.spyOn(download, 'saveBlob').mockImplementation(() => {})
    signInAs('operations_manager', ALL_PERMS)
    renderApp('/admin/stations')
    await userEvent.click(await screen.findByRole('button', { name: 'QR sticker' }))
    const dialog = await screen.findByRole('alertdialog')
    expect(within(dialog).getByText(/stickers already printed stop working/)).toBeInTheDocument()
    expect(issued).toBe(0)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Issue and download' }))
    await screen.findByText('The new QR sticker was downloaded.')
    expect(issued).toBe(1)
    expect(save).toHaveBeenCalledTimes(1)
    expect((save.mock.calls[0]![0] as Blob).type).toBe('image/png')
  })

  it('a role without stations:write sees no QR or add buttons', async () => {
    server.use(http.get('*/api/v1/admin/stations', () => apiOk([{ id: 'st-1', organization_id: 'o', name: 'Dove Station', address: '', lat: 0, lng: 0, enabled: true }], { total: 1 })))
    signInAs('support_agent', ['chargers:read'])
    renderApp('/admin/stations')
    await screen.findByText('Dove Station')
    expect(screen.queryByRole('button', { name: 'QR sticker' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Add station' })).toBeNull()
  })
})
