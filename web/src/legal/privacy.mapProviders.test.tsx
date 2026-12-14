import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import { renderApp, signedOut } from '../test/render'
import { setLanguage } from '../i18n'
import { LEGAL_LAST_UPDATED } from './meta'

const EXPECT = {
  en: {
    recipients: /who sees your data/i,
    providers: [/OpenStreetMap \(the standard map\)/, /Esri \(the satellite layer, only if you choose it\)/, /IP address/, /map area you are viewing/, /We send them no account data: no name, phone number or wallet information/],
    device: /Your language and map layer choices: they stay on your device and are not sent to us/,
  },
  fr: {
    recipients: /qui voit vos données/i,
    providers: [/OpenStreetMap \(le plan standard\)/, /Esri \(la couche satellite, uniquement si vous la choisissez\)/, /adresse IP/, /zone de carte que vous regardez/, /Nous ne leur transmettons aucune donnée de compte : ni nom, ni numéro de téléphone, ni information de portefeuille/],
    device: /Vos choix de langue et de fond de carte : ils restent sur votre appareil et ne nous sont pas envoyés/,
  },
  rw: {
    recipients: /ababona amakuru yawe/i,
    providers: [/OpenStreetMap \(ikarita isanzwe\)/, /Esri \(amashusho ya satelite, niba uyahisemo gusa\)/, /aderesi ya IP/, /igice cy’ikarita urimo urebe/, /Ntitubaha amakuru ya konti: nta izina, nimero ya telefone cyangwa amakuru y’ikofi/],
    device: /Ururimi n’ubwoko bw’ikarita wahisemo: bibikwa ku gikoresho cyawe gusa/,
  },
} as const

describe('privacy policy: map providers', () => {
  it.each(['en', 'rw', 'fr'] as const)('%s names both tile providers, what their request carries, and that no account data is sent', async (lng) => {
    await setLanguage(lng)
    signedOut()
    renderApp('/privacy')
    await screen.findByRole('heading', { level: 1 })
    const article = document.querySelector('article') as HTMLElement
    const heading = within(article).getByRole('heading', { level: 2, name: EXPECT[lng].recipients })
    const section = heading.closest('section') as HTMLElement
    const item = within(section)
      .getAllByRole('listitem')
      .find((li) => /OpenStreetMap/.test(li.textContent ?? ''))
    expect(item, 'a list item about the map providers in "who sees your data"').toBeDefined()
    for (const needle of EXPECT[lng].providers) expect(item!.textContent).toMatch(needle)
    // the satellite layer is optional, and the choice stays on the device
    expect(article.textContent).toMatch(EXPECT[lng].device)
  })

  it.each(['en', 'rw', 'fr'] as const)('%s still says the location is never stored', async (lng) => {
    await setLanguage(lng)
    signedOut()
    renderApp('/privacy')
    await screen.findByRole('heading', { level: 1 })
    expect(document.querySelector('article')!.textContent).toMatch(lng === 'en' ? /never stored/i : lng === 'fr' ? /jamais (conservée|enregistrée|stockée)/i : /ntibikomeza|ntibibikwa|ntibibikirwa|ntiyigera/i)
  })

  it('the last-updated date is today (14 December 2026)', async () => {
    expect(LEGAL_LAST_UPDATED).toBe('2026-12-14')
    signedOut()
    renderApp('/privacy')
    await screen.findByRole('heading', { level: 1 })
    const time = document.querySelector('time')!
    expect(time).toHaveAttribute('datetime', '2026-12-14')
    expect(time).toHaveTextContent('14 December 2026')
  })
})
