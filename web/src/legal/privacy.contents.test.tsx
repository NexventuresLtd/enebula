import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import { renderApp, signedOut } from '../test/render'
import { setLanguage } from '../i18n'

async function privacyText(lng: 'en' | 'rw' | 'fr' = 'en') {
  await setLanguage(lng)
  signedOut()
  renderApp('/privacy')
  await screen.findByRole('heading', { level: 1 })
  return document.querySelector('article')!.textContent!
}

describe('privacy policy contents', () => {
  it('lists the personal data the system actually stores', async () => {
    const text = await privacyText()
    for (const needle of [
      /phone number/i,
      /masked/i,
      /\+25078\*{5}56/, // the API's masking format
      /your name.*optional/i,
      /email address.*optional/i,
      /wallet.*ledger/i,
      /hash of your wallet PIN/i,
      /payment records/i,
      /phone number used for the mobile-money payment/i,
      /payment provider's reference/i,
      /charging history/i,
      /energy delivered/i,
      /IP address of your device/i,
      /short-lived rate-limit counters/i,
      /not written to our audit logs/i,
      /raw responses from payment providers/i,
      /notifications \(webhooks\)/i,
      /notifications we send you/i,
      /when you last signed in/i,
      /suspended/i,
      /sign-in codes.*stored only as hashes.*phone number.*never completed/i,
    ]) {
      expect(text).toMatch(needle)
    }
  })

  it('says location is not stored', async () => {
    const text = await privacyText()
    expect(screen.getByRole('heading', { name: /what we do not store/i })).toBeInTheDocument()
    expect(text).toMatch(/location.*never stored/i)
  })

  it('names the law and the NCSA', async () => {
    const text = await privacyText()
    expect(text).toContain('Law N° 058/2021 of 13/10/2021')
    expect(text).toContain('National Cyber Security Authority (NCSA)')
  })

  it('states purposes, recipients, retention, security and user rights', async () => {
    await privacyText()
    for (const h of [/why we use it/i, /who sees your data/i, /how long we keep it/i, /how we protect it/i, /your rights/i, /legal basis/i]) {
      expect(screen.getByRole('heading', { level: 2, name: h })).toBeInTheDocument()
    }
    const text = document.querySelector('article')!.textContent!
    expect(text).toMatch(/partner sites.*own chargers.*masked/i)
    expect(text).toMatch(/to be confirmed by counsel/i)
    expect(text).toMatch(/codes expire after minutes and session tokens after days/i)
    expect(text).toMatch(/deleted automatically shortly afterwards \(typically within a day for codes and about a month for tokens\)/i)
    expect(text).not.toMatch(/only for a short time/i)
    for (const right of [/access/i, /rectification/i, /erased/i, /object/i, /portab/i, /complaint with the National Cyber Security Authority/i, /solely on automated processing/i]) {
      expect(text).toMatch(right)
    }
    expect(text).toContain('info@enebularw.com')
  })

  it.each(['rw', 'fr'] as const)('the %s version also names the law, the NCSA and the contact', async (lng) => {
    const text = await privacyText(lng)
    expect(text).toContain('058/2021')
    expect(text).toContain('NCSA')
    expect(text).toContain('info@enebularw.com')
    expect(text).toMatch(/\+25078\*{5}56/)
  })
})
