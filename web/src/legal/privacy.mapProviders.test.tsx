import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import { renderApp, signedOut } from '../test/render'
import { setLanguage } from '../i18n'
import { LEGAL_LAST_UPDATED } from './meta'

const EXPECT = {
  en: {
    recipients: /who sees your data/i,
    providers: [/goes to the provider of the layer you are viewing/, /OpenStreetMap \(the standard map, shown by default\)/, /only if you choose the satellite layer, Esri/, /like any web request/, /IP address/, /map area you are viewing/, /standard browser headers \(such as your browser and device type and the page the request came from\)/, /We send them no account data: no name, phone number or wallet information/],
    device: /Your language and map layer choices: they stay on your device and are not sent to us/,
  },
  fr: {
    recipients: /qui voit vos données/i,
    providers: [/envoyée au fournisseur de la couche que vous consultez/, /OpenStreetMap \(le plan standard, affiché par défaut\)/, /uniquement si vous choisissez la couche satellite, Esri/, /comme toute requête web/, /adresse IP/, /zone de carte que vous regardez/, /en-têtes habituels du navigateur \(comme le type de navigateur et d'appareil et la page d'où provient la requête\)/, /Nous ne leur transmettons aucune donnée de compte : ni nom, ni numéro de téléphone, ni information de portefeuille/],
    device: /Vos choix de langue et de fond de carte : ils restent sur votre appareil et ne nous sont pas envoyés/,
  },
  rw: {
    recipients: /ababona amakuru yawe/i,
    providers: [/bujya ku mutanga w’ubwoko bw’ikarita urimo urebe/, /OpenStreetMap \(ikarita isanzwe, igaragara mu busanzwe\)/, /niba uhisemo amashusho ya satelite gusa, Esri/, /nk’ubusabe ubwo ari bwo bwose bwa interineti/, /aderesi ya IP/, /igice cy’ikarita urimo urebe/, /imitwe isanzwe ya mushakisha \(nk’ubwoko bwa mushakisha n’igikoresho n’urupapuro ubusabe buturukaho\)/, /Ntitubaha amakuru ya konti: nta izina, nimero ya telefone cyangwa amakuru y’ikofi/],
    device: /Ururimi n’ubwoko bw’ikarita wahisemo: bibikwa ku gikoresho cyawe gusa/,
  },
} as const

describe('privacy policy: map providers', () => {
  it.each(['en', 'rw', 'fr'] as const)('%s says the request goes to the provider of the layer being viewed (OpenStreetMap by default, Esri only for satellite), what it carries, and that no account data is sent', async (lng) => {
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

  it('the last-updated date is today (16 December 2026)', async () => {
    expect(LEGAL_LAST_UPDATED).toBe('2026-12-16')
    signedOut()
    renderApp('/privacy')
    await screen.findByRole('heading', { level: 1 })
    const time = document.querySelector('time')!
    expect(time).toHaveAttribute('datetime', '2026-12-16')
    expect(time).toHaveTextContent('16 December 2026')
  })
})
