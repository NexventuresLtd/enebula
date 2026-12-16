import { describe, expect, it } from 'vitest'
import en from './locales/en.json'
import rw from './locales/rw.json'
import fr from './locales/fr.json'

/** Each language must say the same things about password sign-in; patterns are per language. */
const COVERAGE: Record<'en' | 'rw' | 'fr', [string, RegExp][]> = {
  en: [
    ['one-way hash of the password', /password[^.]*one-way hash \(never the password itself\)/i],
    ['phone verified and when', /phone number has been verified, and when/i],
    ['must-change flag and last change', /must change your password[^.]*last changed/i],
    ['failed sign-ins and temporary lock', /failed sign-ins[^.]*temporary lock/i],
    ['sign-in version number', /sign-in version number/i],
    ['staff never see password or hash', /nobody, including Enebula staff, can see your password or its hash/i],
    ['recovery by email, else by support', /reset your password yourself with a code[\s\S]*?no recovery by SMS[\s\S]*?support resets it after checking your identity/i],
    ['paying from own number verifies it', /own number is what verifies it/i],
  ],
  fr: [
    ['one-way hash of the password', /mot de passe[^.]*empreinte à sens unique \(jamais le mot de passe lui-même\)/i],
    ['phone verified and when', /numéro de téléphone ait été vérifié, et la date/i],
    ['must-change flag and last change', /devez changer votre mot de passe[^.]*dernier changement/i],
    ['failed sign-ins and temporary lock', /connexions échouées[^.]*verrouillage temporaire/i],
    ['sign-in version number', /numéro de version de connexion/i],
    ['staff never see password or hash', /personne, y compris le personnel d'Enebula, ne peut voir votre mot de passe ni son empreinte/i],
    ['recovery by email, else by support', /réinitialiser vous-même votre mot de passe[\s\S]*?aucune récupération par SMS[\s\S]*?support le réinitialise après avoir vérifié votre identité/i],
    ['paying from own number verifies it', /numéro propre au compte est ce qui le vérifie/i],
  ],
  rw: [
    ['one-way hash of the password', /ijambobanga[^.]*ishusho ihishe idasubirana/i],
    ['phone verified and when', /nimero ya telefoni yawe yaremejwe n'igihe yemerejwe/i],
    ['must-change flag and last change', /guhindura ijambobanga[^.]*riheruka guhindurwa/i],
    ['failed sign-ins and temporary lock', /ibigeragezo byo kwinjira byanze[^.]*by'agateganyo/i],
    ['sign-in version number', /Nomero y'ubwoko bwo kwinjira/i],
    ['staff never see password or hash', /harimo n'abakozi ba Enebula, ushobora kubona ijambobanga ryawe cyangwa ishusho yaryo/i],
    ['recovery by email, else by support', /kwihindurira ijambobanga[\s\S]*?Nta kugarura konti hakoreshejwe SMS[\s\S]*?kugenzura uwo uri we/i],
    ['paying from own number verifies it', /kwishyura kuri konti ukoresheje nimero ya konti ubwayo ni cyo kiyemeza/i],
  ],
}
const TERMS: Record<'en' | 'rw' | 'fr', RegExp> = {
  en: /Register your own phone number, and keep your password and your wallet PIN secret/i,
  fr: /Enregistrez votre propre numéro de téléphone et gardez secrets votre mot de passe et le code PIN/i,
  rw: /Iyandikishe ukoresheje nimero ya telefoni yawe bwite[^.]*ijambobanga ryawe n'umubare w'ibanga/i,
}
const CATALOGUES = { en, rw, fr } as const

describe.each(Object.entries(CATALOGUES) as ['en' | 'rw' | 'fr', typeof en][])('%s legal text covers password sign-in', (lng, cat) => {
  const privacy = JSON.stringify(cat.legal.privacy.sections.data.items)
  it.each(COVERAGE[lng])('Privacy: %s', (_name, re) => {
    expect(privacy).toMatch(re)
  })
  it('Terms: register your own number and keep password and PIN secret', () => {
    expect(cat.legal.terms.sections.account.body.join(' ')).toMatch(TERMS[lng])
  })
})
