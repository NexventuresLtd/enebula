import { describe, expect, it } from 'vitest'
import en from '../../i18n/en.json'
import rw from '../../i18n/rw.json'
import fr from '../../i18n/fr.json'
import featureEn from './locales/en.json'
import featureRw from './locales/rw.json'
import featureFr from './locales/fr.json'
import { PAYMENT_CHANNELS } from './chargingTypes'

function merged(main: object, feature: object): object {
  const out: Record<string, unknown> = JSON.parse(JSON.stringify(main))
  for (const [k, v] of Object.entries(feature)) {
    const cur = out[k]
    out[k] = v && typeof v === 'object' && cur && typeof cur === 'object' ? merged(cur, v) : v
  }
  return out
}

const catalogues = { en: merged(en, featureEn), rw: merged(rw, featureRw), fr: merged(fr, featureFr) } as const

function lookup(obj: unknown, path: string): unknown {
  return path.split('.').reduce<unknown>((o, k) => (o && typeof o === 'object' ? (o as Record<string, unknown>)[k] : undefined), obj)
}

/** Keys the charging screens build from data (a status, an error code, a ledger type), so no `t('literal')` scan sees them. */
const DYNAMIC = [
  ...PAYMENT_CHANNELS.map((c) => `topup.channel.${c}`),
  ...['pending', 'successful', 'failed', 'cancelled', 'expired', 'reversed', 'refunded', 'other'].map((s) => `topup.status.${s}`),
  ...['successful', 'failed', 'cancelled', 'expired', 'reversed', 'refunded'].flatMap((s) => [`topup.outcome.${s}.title`, `topup.outcome.${s}.body`]),
  ...['deposit', 'charge', 'refund', 'reversal', 'adjustment', 'other'].map((x) => `wallet.entryType.${x}`),
  ...['starting', 'charging', 'stopping', 'interrupted', 'finalising', 'completed', 'failed', 'unknown'].map((x) => `session.state.${x}`),
  ...[
    'guest_request', 'low_balance', 'max_duration', 'max_energy', 'charger_fault', 'admin', 'lost_contact', 'ev_disconnected',
    'remote_start_rejected', 'remote_start_failed', 'charger_offline', 'start_timeout', 'other',
  ].map((x) => `session.stopReason.${x}`),
  // error.code → message (the API's codes; the app never shows status text)
  ...[
    'connector_busy', 'qr_mismatch', 'qr_invalid', 'balance_too_low', 'charger_offline', 'connector_unavailable', 'connector_reserved',
    'tariff_unavailable', 'charging_unavailable', 'session_not_found', 'not_stoppable',
    'pin_locked', 'no_pin', 'invalid_pin', 'account_suspended', 'idempotency_conflict', 'channel_unavailable', 'invalid_channel',
    'payments_unavailable', 'wallet_not_found', 'current_pin_required', 'wrong_pin_locked', 'wrong_pin_unknown', 'rate_limited', 'network_error',
  ].map((c) => `errors.${c}`),
  'errors.wrong_pin_one',
  'errors.wrong_pin_other',
]

describe('charging screens: the keys built from data exist in en, rw and fr', () => {
  it.each(Object.entries(catalogues))('%s', (_lng, catalogue) => {
    expect(DYNAMIC.filter((k) => typeof lookup(catalogue, k) !== 'string' || (lookup(catalogue, k) as string).trim() === '')).toEqual([])
  })
})
