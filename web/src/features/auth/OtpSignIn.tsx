import { useEffect, useState, type FormEvent } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { Button } from '../../components/Button'
import { Field, TextInput } from '../../components/Field'
import { FormError } from '../../components/FormError'
import { PhoneInput } from '../../components/PhoneInput'
import { homeFor } from '../../app/roles'
import { ApiError } from '../../lib/api'
import { requestOtp, safeNext, verifyOtp } from '../../lib/auth'
import { errorMessage } from '../../lib/errors'
import { DEFAULT_DIAL_CODE, toInternational } from '../../lib/phone'
import { AuthLayout } from './AuthLayout'
import { useSignInChrome } from './signInChrome'

/** Seconds before "Send a new code" is offered again. */
export const RESEND_COOLDOWN_S = 30

/** Counts down from `seconds` once per second after `start()`. */
function useCountdown() {
  const [left, setLeft] = useState(0)
  const running = left > 0
  useEffect(() => {
    if (!running) return
    const id = setInterval(() => setLeft((n) => Math.max(0, n - 1)), 1000)
    return () => clearInterval(id)
  }, [running])
  return { left, start: (seconds: number) => setLeft(seconds) }
}

/**
 * Customer sign-in with an SMS code: phone → code (POST /auth/otp/request, /auth/otp/verify).
 * Only offered while GET /config says codes can be sent. `onUnavailable` is called when the
 * API answers 503 otp_unavailable (the code path was switched off after /config was read).
 */
export default function OtpSignIn({ onUsePassword, onUnavailable }: { onUsePassword: () => void; onUnavailable: (message: string) => void }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const [step, setStep] = useState<'phone' | 'code'>('phone')
  const [phone, setPhone] = useState(DEFAULT_DIAL_CODE)
  const [sentTo, setSentTo] = useState('')
  const [code, setCode] = useState('')
  const [devCode, setDevCode] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [staffAccount, setStaffAccount] = useState(false)
  const [busy, setBusy] = useState(false)
  const cooldown = useCountdown()

  async function sendCode(e?: FormEvent) {
    e?.preventDefault()
    setError(null)
    setStaffAccount(false)
    const intl = toInternational(phone)
    if (intl === '' || intl === DEFAULT_DIAL_CODE) {
      setError(t('auth.phoneRequired'))
      return
    }
    setBusy(true)
    try {
      const res = await requestOtp(intl)
      setSentTo(intl)
      setDevCode(res.dev_code ?? null)
      setCode('')
      setStep('code')
      cooldown.start(RESEND_COOLDOWN_S)
    } catch (err) {
      if (err instanceof ApiError && err.code === 'otp_unavailable') {
        onUnavailable(errorMessage(t, err))
        return
      }
      setError(errorMessage(t, err))
    } finally {
      setBusy(false)
    }
  }

  async function verify(e: FormEvent) {
    e.preventDefault()
    setError(null)
    if (!/^\d{6}$/.test(code)) {
      setError(t('auth.codeRequired'))
      return
    }
    setBusy(true)
    try {
      const s = await verifyOtp(sentTo, code)
      navigate(safeNext(params.get('next')) ?? homeFor(s.user.role), { replace: true })
    } catch (err) {
      if (err instanceof ApiError && err.code === 'use_staff_login') setStaffAccount(true)
      else setError(errorMessage(t, err))
      setBusy(false)
    }
  }

  const { notice, footer } = useSignInChrome()

  const staffNotice = staffAccount && (
    <div role="alert" className="my-3 rounded-xl bg-warning-50 px-3 py-2.5 text-sm text-warning-800">
      <p>{t('errors.use_staff_login')}</p>
      <Link to="/staff/signin" className="mt-1 inline-block font-semibold underline underline-offset-2">
        {t('auth.goToStaff')}
      </Link>
    </div>
  )

  return (
    <AuthLayout
      title={step === 'phone' ? t('auth.signInTitle') : t('auth.codeTitle')}
      subtitle={step === 'phone' ? t('auth.signInSubtitle') : t('auth.codeSentTo', { phone: sentTo })}
      notice={notice}
      footer={footer}
    >
      {step === 'phone' ? (
        <form onSubmit={sendCode} noValidate>
          <Field label={t('auth.phoneLabel')} hint={t('auth.phoneHint')}>
            {(p) => <PhoneInput {...p} value={phone} onChange={(e) => setPhone(e.target.value)} autoFocus />}
          </Field>
          <FormError>{error}</FormError>
          <Button type="submit" block busy={busy}>
            {busy ? t('auth.sending') : t('auth.sendCode')}
          </Button>
          <div className="mt-3 text-center">
            <Button variant="ghost" size="sm" onClick={onUsePassword} disabled={busy}>
              {t('auth.usePassword')}
            </Button>
          </div>
        </form>
      ) : (
        <form onSubmit={verify} noValidate>
          {devCode && (
            <div role="note" className="mb-4 rounded-xl border border-dashed border-warning-600 bg-warning-50 px-3 py-2.5 text-sm text-warning-800">
              <p className="font-semibold">
                {t('auth.devCodeLabel')}: <span className="font-mono tabular text-base tracking-widest">{devCode}</span>
              </p>
              <p className="mt-0.5 text-xs">{t('auth.devCodeHint')}</p>
            </div>
          )}
          <Field label={t('auth.codeLabel')}>
            {(p) => (
              <TextInput
                {...p}
                value={code}
                onChange={(e) => setCode(e.target.value.replace(/\D/g, '').slice(0, 6))}
                inputMode="numeric"
                autoComplete="one-time-code"
                maxLength={6}
                className="tabular tracking-[0.4em]"
                autoFocus
              />
            )}
          </Field>
          <FormError>{error}</FormError>
          {staffNotice}
          <Button type="submit" block busy={busy}>
            {busy ? t('auth.verifying') : t('auth.verify')}
          </Button>
          <div className="mt-3 flex justify-between gap-2">
            <Button variant="ghost" size="sm" onClick={() => setStep('phone')} disabled={busy}>
              {t('auth.changeNumber')}
            </Button>
            <Button variant="ghost" size="sm" onClick={() => void sendCode()} disabled={busy || cooldown.left > 0}>
              {cooldown.left > 0 ? t('auth.resendIn', { seconds: cooldown.left }) : t('auth.resend')}
            </Button>
          </div>
        </form>
      )}
    </AuthLayout>
  )
}
