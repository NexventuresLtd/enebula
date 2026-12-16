import { useState, type FormEvent } from 'react'
import { useAuth } from '../../app/auth.store'
import { Button } from '../../components/Button'
import { Card, SectionHeader } from '../../components/Card'
import { Field, TextInput } from '../../components/Field'
import { FormError } from '../../components/FormError'
import { api, ApiError } from '../../lib/api'
import { reloadUser, type OtpRequestReply } from '../../lib/auth'
import { useConfig } from '../../lib/config'
import { errorMessage } from '../../lib/errors'
import { DevCode } from '../auth/DevCode'
import { useTranslation } from './i18n'

/** A customer adds or changes their e-mail, proven with a mailed code. */
export function EmailSettings() {
  const { t, i18n } = useTranslation()
  const { config } = useConfig()
  const current = useAuth((s) => s.user?.email)
  const [email, setEmail] = useState('')
  const [sentTo, setSentTo] = useState('')
  const [code, setCode] = useState('')
  const [devCode, setDevCode] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [saved, setSaved] = useState(false)
  const [busy, setBusy] = useState(false)
  if (!config.auth.email) return null
  const lang = i18n.resolvedLanguage ?? 'en'

  async function submit(e: FormEvent) {
    e.preventDefault()
    setError(null)
    setSaved(false)
    setBusy(true)
    try {
      if (!sentTo) {
        const res = await api.post<OtpRequestReply>('/auth/email/link', { email: email.trim(), lang })
        setSentTo(email.trim())
        setDevCode(res.dev_code ?? null)
        setCode('')
      } else {
        await api.post('/auth/email/link/confirm', { email: sentTo, code, lang })
        await reloadUser()
        setSentTo('')
        setEmail('')
        setSaved(true)
      }
    } catch (err) {
      setError(err instanceof ApiError && err.code === 'otp_invalid' ? t('email.badCode') : errorMessage(t, err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section aria-labelledby="email-heading" className="mt-10">
      <SectionHeader>
        <span id="email-heading">{t('email.section')}</span>
      </SectionHeader>
      <Card>
        <p className="mb-4 text-sm text-slate-600">{current ? t('email.current', { email: current }) : t('email.none')}</p>
        {saved && (
          <p role="status" className="mb-4 rounded-xl bg-brand-50 px-3 py-2.5 text-sm text-brand-900">
            {t('email.saved')}
          </p>
        )}
        <form onSubmit={submit} noValidate>
          {!sentTo ? (
            <Field label={t(current ? 'email.newAddress' : 'auth.emailLabel')}>
              {(p) => <TextInput {...p} type="email" autoComplete="email" value={email} onChange={(e) => setEmail(e.target.value)} />}
            </Field>
          ) : (
            <>
              <p className="mb-3 text-sm text-slate-600">{t('email.sentTo', { email: sentTo })}</p>
              <DevCode code={devCode} />
              <Field label={t('auth.codeLabel')}>
                {(p) => <TextInput {...p} value={code} inputMode="numeric" autoComplete="one-time-code" maxLength={6} onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))} />}
              </Field>
            </>
          )}
          <FormError>{error}</FormError>
          <div className="flex flex-wrap gap-2">
            <Button type="submit" busy={busy} disabled={sentTo ? code.length !== 6 : email.trim() === ''}>
              {sentTo ? t('email.confirm') : t('auth.sendCode')}
            </Button>
            {sentTo && (
              <Button variant="ghost" onClick={() => setSentTo('')} disabled={busy}>
                {t('email.change')}
              </Button>
            )}
          </div>
        </form>
      </Card>
    </section>
  )
}
