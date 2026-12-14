import { http } from 'msw'
import { apiOk, server } from './server'
import type { LedgerEntryDto, PaymentDto, ReceiptDto, SessionDto, WalletDto } from '../features/customer/chargingTypes'

let n = 0
const id = (prefix: string) => `0193f5f2-${prefix}-7000-8000-${String(++n).padStart(12, '0')}`

export function makeWallet(over: Partial<WalletDto> = {}): WalletDto {
  return { balance: { total: 12_500, held: 0, available: 12_500 }, currency: 'RWF', has_pin: true, pin_locked: false, ...over }
}

export function makeLedgerEntry(over: Partial<LedgerEntryDto> = {}): LedgerEntryDto {
  return { id: ++n, type: 'deposit', amount: 5000, balance_after: 17_500, note: '', created_at: '2026-12-14T09:30:00Z', ...over }
}

export function makePayment(over: Partial<PaymentDto> = {}): PaymentDto {
  return {
    id: id('9000'),
    reference: 'EBC-TOPUP-0001',
    amount: 5000,
    currency: 'RWF',
    channel: 'mtn_momo',
    status: 'pending',
    phone_masked: '+25078*****01',
    created_at: '2026-12-14T09:30:00Z',
    updated_at: '2026-12-14T09:30:00Z',
    ...over,
  }
}

export function makeSession(over: Partial<SessionDto> = {}): SessionDto {
  return {
    id: id('5e55'),
    state: 'charging',
    connector: { id: id('c000'), number: 1, type: 'CCS2' },
    station: { id: id('5000'), name: 'Dove Hotel Kigali' },
    started_at: '2026-12-14T09:30:00Z',
    stopped_at: null,
    duration_s: 600,
    energy_wh: 1234,
    cost_rwf: 432,
    power_w: 7400,
    price_per_kwh_rwf: 350,
    wallet: { available_rwf: 12_000 },
    stop_reason: null,
    stoppable: true,
    receipt_id: null,
    simulated: false,
    ...over,
  }
}

export function makeReceipt(over: Partial<ReceiptDto> = {}): ReceiptDto {
  return {
    id: id('7ec0'),
    number: 'EBC-2026-000042',
    session_id: id('5e55'),
    customer: { phone_masked: '+25078*****56' },
    station: { name: 'Dove Hotel Kigali', address: 'KG 7 Ave, Kigali' },
    connector: { number: 1 },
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
    fiscal_status: 'not_ebm',
    simulated: false,
    ...over,
  }
}

/** Answers GET /wallet. */
export function serveWallet(wallet: WalletDto = makeWallet()) {
  server.use(http.get('*/api/v1/wallet', () => apiOk(wallet)))
}
