// LEGAL-REVIEW: draft Terms & Conditions (text in src/legal/locales/*.json, legal.terms).
// Needs counsel review before launch. The minimum top-up is deliberately not
// written here: it is server configuration ("set by Enebula").
import { LegalDocument } from './LegalDocument'

const TERMS_SECTIONS = ['service', 'account', 'wallet', 'charging', 'refunds', 'acceptableUse', 'liability', 'law', 'changes', 'contact'] as const

export default function Terms() {
  return <LegalDocument docKey="legal.terms" sections={TERMS_SECTIONS} />
}
