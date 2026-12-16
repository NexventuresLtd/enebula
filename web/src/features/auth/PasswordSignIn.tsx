import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { Button } from '../../components/Button'
import { Field, TextInput } from '../../components/Field'
import { FormError } from '../../components/FormError'
import { PhoneInput } from '../../components/PhoneInput'
import { SecretInput } from '../../components/SecretInput'
import { homeFor } from '../../app/roles'
import { ApiError } from '../../lib/api'
import { PASSWORD_MIN_CHARS, passwordLogin, registerAccount, safeNext } from '../../lib/auth'
import { errorMessage } from '../../lib/errors'
import { DEFAULT_DIAL_CODE, toInternational } from '../../lib/phone'
import { AuthLayout } from './AuthLayout'
import { PasskeyButton } from './PasskeyButton'
import { useSignInChrome } from './signInChrome'
import { useConfig } from '../../lib/config'

type ErrorField = 'phone' | 'name' | 'password' | 'form'
interface Failure {
  field: ErrorField
  message: string
  /** A new object per failure, so focus moves again even when the text is the same. */
  seq: number
}

const PHONE_CODES = new Set(['invalid_phone', 'phone_taken'])
const NAME_CODES = new Set(['invalid_full_name'])
const PASSWORD_CODES = new Set(['password_too_short', 'password_too_long', 'password_is_phone', 'password_too_common'])

/**
 * Customer sign-in with a phone number and a password (POST /auth/login), or account creation
 * (POST /auth/register) with `register`. Errors are shown by `error.code`; a wrong sign-in never
 * says which part was wrong. The password lives only in this component's state: it is cleared
 * after every failed attempt, never put in a URL (the form posts to itself, it has no GET
 * fallback), a log or a storage.
 */
export default function PasswordSignIn({
  register,
  otpAvailable,
  notice: flash,
  onSwitch,
}: {
  register: boolean
  otpAvailable: boolean
  /** A message from the previous screen (for example "SMS codes are not available"). */
  notice?: string | null
  onSwitch: (to: 'signin' | 'register' | 'otp') => void
}) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const [phone, setPhone] = useState(DEFAULT_DIAL_CODE)
  const [name, setName] = useState('')
  const [password, setPassword] = useState('')
  const [failure, setFailure] = useState<Failure | null>(null)
  const [busy, setBusy] = useState(false)
  const seq = useRef(0)
  const refs = {
    phone: useRef<HTMLInputElement>(null),
    name: useRef<HTMLInputElement>(null),
    password: useRef<HTMLInputElement>(null),
  }
  const { notice, footer } = useSignInChrome()
  const { config } = useConfig()
  const search = params.size ? `?${params}` : ''

  // The first error gets the focus: its own field, or the password field for a message about the form.
  useEffect(() => {
    if (!failure) return
    const target = failure.field === 'form' ? 'password' : failure.field
    refs[target].current?.focus()
    // eslint-disable-next-line react-hooks/exhaustive-deps -- the refs are stable; only a new failure moves focus
  }, [failure])

  function fail(field: ErrorField, message: string) {
    setFailure({ field, message, seq: ++seq.current })
  }

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (busy) return
    setFailure(null)
    const intl = toInternational(phone)
    if (intl === '' || intl === DEFAULT_DIAL_CODE) return fail('phone', t('auth.phoneRequired'))
    if (password === '') return fail('password', t(register ? 'auth.newPasswordRequired' : 'auth.passwordRequired'))
    if (register && [...password].length < PASSWORD_MIN_CHARS) return fail('password', t('errors.password_too_short'))
    setBusy(true)
    try {
      const s = register ? await registerAccount(intl, password, name.trim()) : await passwordLogin(intl, password)
      navigate(safeNext(params.get('next')) ?? homeFor(s.user.role), { replace: true })
    } catch (err) {
      setPassword('')
      const code = err instanceof ApiError ? err.code : ''
      if (code === 'invalid_credentials') fail('form', t('auth.invalidCredentials'))
      else if (PHONE_CODES.has(code)) fail('phone', errorMessage(t, err))
      else if (NAME_CODES.has(code)) fail('name', errorMessage(t, err))
      else if (PASSWORD_CODES.has(code)) fail('password', errorMessage(t, err))
      else fail('form', errorMessage(t, err))
      setBusy(false)
    }
  }

  const err = (field: ErrorField) => (failure?.field === field ? failure.message : undefined)

  return (
    <AuthLayout
      title={register ? t('auth.createTitle') : t('auth.signInTitle')}
      subtitle={register ? t('auth.createSubtitle') : t('auth.signInPasswordSubtitle')}
      notice={notice}
      footer={footer}
    >
      {flash && (
        <p role="status" className="mb-4 rounded-xl bg-warning-50 px-3 py-2.5 text-sm text-warning-800">
          {flash}
        </p>
      )}
      {/* method="post": if scripts fail, the browser must never fall back to a GET that puts the password in the address. */}
      <form onSubmit={submit} method="post" noValidate>
        <Field label={t('auth.phoneLabel')} hint={t('auth.phoneHint')} error={err('phone')}>
          {(p) => <PhoneInput {...p} ref={refs.phone} autoComplete="username tel" value={phone} onChange={(e) => setPhone(e.target.value)} autoFocus />}
        </Field>
        {register && (
          <Field label={t('auth.nameLabel')} optional error={err('name')}>
            {(p) => <TextInput {...p} ref={refs.name} autoComplete="name" value={name} onChange={(e) => setName(e.target.value)} maxLength={100} />}
          </Field>
        )}
        <Field
          label={register ? t('auth.newPasswordLabel') : t('auth.passwordLabel')}
          hint={register ? t('auth.passwordPolicyHint') : undefined}
          error={err('password')}
        >
          {(p) => (
            <SecretInput
              {...p}
              ref={refs.password}
              autoComplete={register ? 'new-password' : 'current-password'}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
            />
          )}
        </Field>
        <FormError>{err('form')}</FormError>
        <Button type="submit" block busy={busy}>
          {register ? (busy ? t('auth.creatingAccount') : t('auth.createAccount')) : busy ? t('auth.signingIn') : t('auth.signIn')}
        </Button>
        {!register && !config.auth.email && <p className="mt-3 text-xs leading-5 text-slate-600">{t('auth.forgotPassword')}</p>}
        {!register && config.auth.email && (
          <div className="mt-3 flex flex-wrap justify-between gap-x-4 gap-y-1 text-sm">
            <Link to={`/forgot${search}`} className="font-semibold text-brand-800 underline underline-offset-2">
              {t('email.forgot')}
            </Link>
            <Link to={`/signin/email${search}`} className="font-semibold text-brand-800 underline underline-offset-2">
              {t('email.useCode')}
            </Link>
          </div>
        )}
        {!register && <PasskeyButton />}
        <div className="mt-3 flex flex-col items-center gap-1">
          <Button variant="ghost" size="sm" onClick={() => onSwitch(register ? 'signin' : 'register')} disabled={busy}>
            {register ? t('auth.goToSignIn') : t('auth.goToCreate')}
          </Button>
          {otpAvailable && (
            <Button variant="ghost" size="sm" onClick={() => onSwitch('otp')} disabled={busy}>
              {t('auth.useCode')}
            </Button>
          )}
        </div>
      </form>
    </AuthLayout>
  )
}

