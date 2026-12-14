# Translations

`en.json` is the source. `rw.json` (Kinyarwanda) and `fr.json` (French) are
**drafts that need review by native speakers before launch** — each file says so
in `_meta.draft: true` (JSON has no comments). The legal texts under
`legal.terms` and `legal.privacy` are additionally **drafts pending counsel
review** (see `src/legal/`).

Rules:

- Every key in `en.json` exists in the other two files with the same nesting,
  the same `{{placeholders}}` and no empty strings — `i18n.parity.test.ts`
  fails otherwise.
- Never hardcode user-facing text in components; add a key here.
- Error messages are looked up as `errors.<api error code>`; unknown codes fall
  back to the API's own message.

## Texts that belong to one feature

The map and station screens keep their texts in
`src/features/customer/locales/{en,rw,fr}.json`, merged into the same
`translation` namespace when those screens load (`features/customer/i18n.ts`),
so the sign-in and legal pages do not download them. They follow the rules
above (`features/customer/locales.parity.test.ts` checks keys, placeholders and
empty strings, and that no key collides with these app-wide files). Their rw and
fr texts are drafts for native review too.

The long Terms and Privacy texts (`legal.terms.*`, `legal.privacy.*`) live in
`src/legal/locales/{en,rw,fr}.json`, merged the same way when the legal pages
load (`src/legal/i18n.ts`); `src/legal/locales.parity.test.ts` checks them. The
short legal strings (`legal.backToApp`, `legal.draftNotice`, `legal.lastUpdated`,
`legal.contents`) stay in the app-wide files.
