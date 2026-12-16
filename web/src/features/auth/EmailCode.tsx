import { useState, type FormEvent } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { homeFor } from '../../app/roles'
import { Button } from '../../components/Button'
import { Field, TextInput } from '../../components/Field'
import { FormError } from '../../components/FormError'
import { SecretInput } from '../../components/SecretInput'
import { ApiError } from '../../lib/api'
import { PASSWORD_MIN_CHARS, emailLogin, requestEmailCode, resetPassword, safeNext } from '../../lib/auth'
import { errorMessage } from '../../lib/errors'
import { AuthLayout } from './AuthLayout'
import { DevCode } from './DevCode'

const linkClass = 'font-semibold text-slate-700 underline underline-offset-2 hover:text-slate-900'

/**
 * /signin/email (sign in with a code) and /forgot (set a new password): the
 * address, then the code that was mailed to it.
 */
export default function EmailCode({ purpose }: { purpose: 'login' | 'reset' }) {
  const { t, i18n } = useTranslation()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const [email, setEmail] = useState('')
  const [sentTo, setSentTo] = useState('')
  const [code, setCode] = useState('')
  const [password, setPassword] = useState('')
  const [devCode, setDevCode] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const reset = purpose === 'reset'
  const fail = (err: unknown) => setError(err instanceof ApiError && err.code === 'otp_invalid' ? t('email.badCode') : errorMessage(t, err))

  async function send(e?: FormEvent) {
    e?.preventDefault()
    setError(null)
    const to = email.trim()
    if (!/^\S+@\S+\.\S+$/.test(to)) return setError(t('errors.invalid_email'))
    setBusy(true)
    try {
      const res = await requestEmailCode(purpose, to, i18n.resolvedLanguage ?? 'en')
      setSentTo(to)
      setDevCode(res.dev_code ?? null)
      setCode('')
    } catch (err) {
      fail(err)
    } finally {
      setBusy(false)
    }
  }

  async function confirm(e: FormEvent) {
    e.preventDefault()
    setError(null)
    if (!/^\d{6}$/.test(code)) return setError(t('auth.codeRequired'))
    if (reset && [...password].length < PASSWORD_MIN_CHARS) return setError(t('errors.password_too_short'))
    setBusy(true)
    try {
      const s = reset ? await resetPassword(sentTo, code, password) : await emailLogin(sentTo, code)
      navigate(safeNext(params.get('next')) ?? homeFor(s.user.role), { replace: true })
    } catch (err) {
      fail(err)
      setBusy(false)
    }
  }

  return (
    <AuthLayout
      title={t(reset ? 'email.resetTitle' : 'email.loginTitle')}
      subtitle={sentTo ? t('email.sentTo', { email: sentTo }) : t(reset ? 'email.resetSubtitle' : 'email.loginSubtitle')}
      footer={
        <Link to={`/signin${params.size ? `?${params}` : ''}`} className={linkClass}>
          {t('email.back')}
        </Link>
      }
    >
      {!sentTo ? (
        <form onSubmit={send} noValidate>
          <Field label={t('auth.emailLabel')}>
            {(p) => <TextInput {...p} type="email" autoComplete="email" value={email} onChange={(e) => setEmail(e.target.value)} autoFocus />}
          </Field>
          <FormError>{error}</FormError>
          <Button type="submit" block busy={busy}>
            {busy ? t('auth.sending') : t('auth.sendCode')}
          </Button>
        </form>
      ) : (
        <form onSubmit={confirm} method="post" noValidate>
          <DevCode code={devCode} />
          <Field label={t('auth.codeLabel')}>
            {(p) => <TextInput {...p} value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))} inputMode="numeric" autoComplete="one-time-code" maxLength={6} className="tabular tracking-[0.4em]" autoFocus />}
          </Field>
          {reset && (
            <Field label={t('auth.newPasswordLabel')} hint={t('auth.passwordPolicyHint')}>
              {(p) => <SecretInput {...p} autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} />}
            </Field>
          )}
          <FormError>{error}</FormError>
          <Button type="submit" block busy={busy}>
            {reset ? t(busy ? 'auth.savingPassword' : 'auth.savePassword') : t(busy ? 'auth.verifying' : 'auth.verify')}
          </Button>
          <div className="mt-3 flex justify-between gap-2">
            <Button variant="ghost" size="sm" onClick={() => setSentTo('')} disabled={busy}>
              {t('email.change')}
            </Button>
            <Button variant="ghost" size="sm" onClick={() => void send()} disabled={busy}>
              {t('auth.resend')}
            </Button>
          </div>
        </form>
      )}
    </AuthLayout>
  )
}
