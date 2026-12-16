import type { ConnectorDto, StationDto } from './stationTypes'

/** GET /wallet. Money is whole RWF. */
export interface WalletDto {
  balance: { total: number; held: number; available: number }
  currency: string
  has_pin: boolean
  pin_locked: boolean
}

/** One row of GET /wallet/ledger. `amount` is signed: credits positive, debits negative. */
export interface LedgerEntryDto {
  id: number
  type: string
  amount: number
  balance_after: number
  note: string
  created_at: string
}

/** `airtel_money` only appears on payments made before NexPay became the one way to pay. */
export type PaymentChannel = 'mtn_momo' | 'airtel_money'

/** `successful` is the only status that means the money arrived. */
export type PaymentStatus = 'pending' | 'successful' | 'failed' | 'cancelled' | 'expired' | 'reversed' | 'refunded'

/** A top-up: POST /payments/topups (201) and GET /payments/:id. The phone is masked by the API. */
export interface PaymentDto {
  id: string
  reference: string
  amount: number
  currency: string
  channel: PaymentChannel | string
  status: PaymentStatus | string
  failure_code?: string
  phone_masked: string
  created_at: string
  updated_at: string
}

/** GET /qr/:token: what the sticker points at. */
export type QrTargetDto = { kind: 'connector'; connector: ConnectorDto; station: StationDto } | { kind: 'station'; station: StationDto }

/** The charging session resource (R85). */
export interface SessionDto {
  id: string
  state: string
  connector: { id: string; charger_label?: string | null; number: number; type: string }
  station: { id: string; name: string }
  started_at: string | null
  stopped_at: string | null
  duration_s: number
  energy_wh: number
  cost_rwf: number
  power_w: number
  price_per_kwh_rwf: number
  wallet: { available_rwf: number }
  stop_reason: string | null
  stoppable: boolean
  receipt_id: string | null
  simulated: boolean
}

/** The receipt resource (R85): GET /receipts and /receipts/:id. */
export interface ReceiptDto {
  id: string
  number: string
  session_id: string
  customer: { phone_masked: string }
  station: { name: string; address: string }
  connector: { number: number }
  started_at: string
  ended_at: string
  duration_s: number
  energy_wh: number
  unit_price_rwf_kwh: number
  subtotal_rwf: number
  vat_rwf: number
  vat_bps: number
  total_rwf: number
  payment_reference: string
  payment_method: string
  fiscal_status: string
  simulated: boolean
}

/** A page of a list endpoint: `meta.total` says how many exist. */
export interface PageOf<T> {
  items: T[]
  total: number
}
