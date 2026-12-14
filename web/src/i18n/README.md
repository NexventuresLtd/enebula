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
