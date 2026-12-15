import { afterEach, describe, expect, it, vi } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { renderApp, signInAs } from '../../test/render'
import { apiError, apiOk, server } from '../../test/server'
import { makeReceipt } from '../../test/customer'
import { setLanguage } from '../../i18n'
import type { ReceiptDto } from './chargingTypes'

const PDF = new Uint8Array([0x25, 0x50, 0x44, 0x46, 0x2d, 0x31, 0x2e, 0x34])

afterEach(() => {
  vi.restoreAllMocks()
})

async function openReceipt(receipt: ReceiptDto = makeReceipt()) {
  server.use(http.get(`*/api/v1/receipts/${receipt.id}`, () => apiOk(receipt)))
  signInAs('customer')
  const view = renderApp(`/receipts/${receipt.id}`)
  await screen.findByText(receipt.number)
  return { ...view, receipt }
}

const row = (label: string) => screen.getByText(label, { selector: 'dt' }).nextElementSibling!.textContent

describe('Receipt: what it shows', () => {
  it('shows the number, station, connector, times in Kigali time, duration, energy, unit price, subtotal, VAT with its rate, total, payment method and reference', async () => {
    await openReceipt(
      makeReceipt({
        number: 'EBC-2026-000042',
        station: { name: 'Dove Hotel Kigali', address: 'KG 7 Ave, Kigali' },
        connector: { number: 2 },
        started_at: '2026-12-14T09:30:00Z',
        ended_at: '2026-12-14T10:15:00Z',
        duration_s: 2700,
        energy_wh: 12_345,
        unit_price_rwf_kwh: 350,
        subtotal_rwf: 3_661,
        vat_rwf: 659,
        vat_bps: 1800,
        total_rwf: 4_320,
        payment_reference: 'EBC-PAY-0042',
        payment_method: 'Prepaid wallet',
      }),
    )
    expect(screen.getByText('Dove Hotel Kigali')).toBeInTheDocument()
    expect(screen.getByText('KG 7 Ave, Kigali')).toBeInTheDocument()
    expect(row('Connector')).toBe('2')
    expect(row('Started')).toContain('11:30') // 09:30 UTC is 11:30 in Kigali
    expect(row('Ended')).toContain('12:15')
    expect(row('Duration')).toBe('45:00')
    expect(row('Energy')).toBe('12.35 kWh')
    expect(row('Price per kWh')).toBe('350 RWF/kWh')
    expect(row('Subtotal')).toBe('3,661 RWF')
    expect(row('VAT (18%)')).toBe('659 RWF')
    expect(row('Payment method')).toBe('Prepaid wallet')
    expect(row('Payment reference')).toBe('EBC-PAY-0042')
    expect(screen.getByText('4,320')).toBeInTheDocument() // the total, as the big figure
    expect(screen.getByText('4,320').parentElement).toHaveTextContent('4,320 RWF')
  })

  it('shows the phone as the API masked it, and never asks for or shows more', async () => {
    await openReceipt(makeReceipt({ customer: { phone_masked: '+25078*****56' } }))
    expect(row('Customer')).toBe('+25078*****56')
  })

  it('says it is not an EBM fiscal receipt, and marks a simulated session', async () => {
    await openReceipt(makeReceipt({ fiscal_status: 'not_ebm', simulated: true }))
    expect(screen.getByText('This receipt is not an EBM fiscal invoice.')).toBeInTheDocument()
    expect(screen.getByText('Simulated')).toBeInTheDocument()
  })

  it('a fiscal status other than not_ebm does not claim that', async () => {
    await openReceipt(makeReceipt({ fiscal_status: 'something_else' }))
    expect(screen.queryByText('This receipt is not an EBM fiscal invoice.')).toBeNull()
  })

  it('a fractional VAT rate is shown exactly (basis points, no float arithmetic)', async () => {
    await openReceipt(makeReceipt({ vat_bps: 1850 }))
    expect(screen.getByText('VAT (18.5%)', { selector: 'dt' })).toBeInTheDocument()
  })

  it('a receipt that is not found says so', async () => {
    server.use(http.get('*/api/v1/receipts/nope', () => apiError(404, 'not_found')))
    signInAs('customer')
    renderApp('/receipts/nope')
    expect(await screen.findByText('We could not find that receipt.')).toBeInTheDocument()
    expect(screen.getAllByRole('link', { name: 'Charging history' }).every((l) => l.getAttribute('href') === '/history')).toBe(true)
  })

  it('a failed load is an error with Try again', async () => {
    let n = 0
    server.use(http.get('*/api/v1/receipts/r1', () => (++n === 1 ? apiError(429, 'rate_limited') : apiOk(makeReceipt({ id: 'r1' })))))
    signInAs('customer')
    renderApp('/receipts/r1')
    await userEvent.click(await screen.findByRole('button', { name: 'Try again' }))
    expect(await screen.findByText('EBC-2026-000042')).toBeInTheDocument()
  })

  it('is translated: payment method and labels', async () => {
    await setLanguage('fr')
    await openReceipt()
    expect(screen.getByRole('heading', { level: 1, name: 'Reçu' })).toBeInTheDocument()
    expect(screen.getByText('Portefeuille prépayé', { selector: 'dd' })).toBeInTheDocument()
  })
})

describe('Receipt: the PDF', () => {
  function stubDownload() {
    const created: Blob[] = []
    const revoked: string[] = []
    Object.defineProperty(URL, 'createObjectURL', { configurable: true, writable: true, value: vi.fn((b: Blob) => (created.push(b), 'blob:receipt-1')) })
    Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, writable: true, value: vi.fn((u: string) => void revoked.push(u)) })
    const clicks: { download: string; href: string }[] = []
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      clicks.push({ download: this.download, href: this.href })
    })
    return { created, revoked, clicks }
  }

  it('rendersAndDownloadsPdf: fetches the PDF with the signed-in token (not a bare link) and saves it as a file', async () => {
    const { receipt } = await openReceipt(makeReceipt({ number: 'EBC-2026-000042' }))
    const dl = stubDownload()
    let auth: string | null = null
    server.use(
      http.get(`*/api/v1/receipts/${receipt.id}/pdf`, ({ request }) => {
        auth = request.headers.get('authorization')
        return new HttpResponse(PDF, { headers: { 'Content-Type': 'application/pdf' } })
      }),
    )
    expect(screen.queryByRole('link', { name: /PDF/ })).toBeNull() // no bare link to the file
    await userEvent.click(screen.getByRole('button', { name: 'Download PDF' }))
    await waitFor(() => expect(dl.clicks).toHaveLength(1))
    expect(auth).toBe('Bearer tok')
    expect(dl.clicks[0]).toEqual({ download: 'receipt-EBC-2026-000042.pdf', href: 'blob:receipt-1' })
    expect(dl.created).toHaveLength(1)
    expect(dl.created[0]!.type).toBe('application/pdf')
    expect(new Uint8Array(await dl.created[0]!.arrayBuffer())).toEqual(PDF)
    await waitFor(() => expect(dl.revoked).toEqual(['blob:receipt-1'])) // the object URL does not leak
    expect(document.querySelector('a[download]')).toBeNull() // the helper link is not left in the page
  })

  it('shows Preparing… while it downloads, and one click sends one request', async () => {
    const { receipt } = await openReceipt()
    stubDownload()
    let release!: () => void
    const held = new Promise<void>((r) => (release = r))
    let reads = 0
    server.use(
      http.get(`*/api/v1/receipts/${receipt.id}/pdf`, async () => {
        reads++
        await held
        return new HttpResponse(PDF, { headers: { 'Content-Type': 'application/pdf' } })
      }),
    )
    await userEvent.dblClick(screen.getByRole('button', { name: 'Download PDF' }))
    expect(await screen.findByRole('button', { name: 'Preparing the PDF…' })).toBeDisabled()
    release()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Download PDF' })).toBeEnabled())
    expect(reads).toBe(1)
  })

  it('a failed download says so and can be tried again', async () => {
    const { receipt } = await openReceipt()
    const dl = stubDownload()
    let n = 0
    server.use(
      http.get(`*/api/v1/receipts/${receipt.id}/pdf`, () => {
        n++
        return n === 1 ? apiError(503, 'temporarily_unavailable') : new HttpResponse(PDF, { headers: { 'Content-Type': 'application/pdf' } })
      }),
    )
    await userEvent.click(screen.getByRole('button', { name: 'Download PDF' }))
    const alert = await screen.findByText('We cannot prepare the PDF right now. Please try again shortly.')
    expect(alert.closest('[role="alert"]')).not.toBeNull()
    expect(dl.clicks).toHaveLength(0)
    await userEvent.click(screen.getByRole('button', { name: 'Download PDF' }))
    await waitFor(() => expect(dl.clicks).toHaveLength(1))
    expect(screen.queryByText('We cannot prepare the PDF right now. Please try again shortly.')).toBeNull()
  })

  it('a file name built from the receipt number is safe', async () => {
    await openReceipt(makeReceipt({ number: '../EBC/42 "x"' }))
    const dl = stubDownload()
    server.use(http.get(/\/api\/v1\/receipts\/.*\/pdf$/, () => new HttpResponse(PDF, { headers: { 'Content-Type': 'application/pdf' } })))
    await userEvent.click(screen.getByRole('button', { name: 'Download PDF' }))
    await waitFor(() => expect(dl.clicks).toHaveLength(1))
    expect(dl.clicks[0]!.download).toMatch(/^receipt-[A-Za-z0-9._-]+\.pdf$/)
    expect(dl.clicks[0]!.download).not.toContain('/')
  })
})

