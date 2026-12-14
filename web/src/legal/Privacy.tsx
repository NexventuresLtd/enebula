// LEGAL-REVIEW: draft Privacy Policy (text in src/legal/locales/*.json, legal.privacy).
// Written from what the system actually stores (backend/migrations 0001 +
// 0013): users.phone/email, customer_profiles.full_name + pin_hash, wallets and
// wallet_ledger_entries, payments (+ phone, provider_ref), charging_sessions,
// receipts, audit_logs.ip, otp_codes.code_hash, refresh_tokens (hashed).
// Customer coordinates are a query parameter of GET /stations only and are not
// stored; request logs record the route pattern, not the query string.
// Retention periods: to be confirmed by counsel. Needs counsel review.
import { LegalDocument } from './LegalDocument'

const PRIVACY_SECTIONS = ['controller', 'data', 'notStored', 'purposes', 'legalBasis', 'recipients', 'retention', 'security', 'rights', 'changes', 'contact'] as const

export default function Privacy() {
  return <LegalDocument docKey="legal.privacy" sections={PRIVACY_SECTIONS} />
}
