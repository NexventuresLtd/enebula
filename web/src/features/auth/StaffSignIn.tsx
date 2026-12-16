import { useState, type FormEvent } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { Button } from '../../components/Button'
import { Field, TextInput } from '../../components/Field'
import { SecretInput } from '../../components/SecretInput'
import { FormError } from '../../components/FormError'
import { homeFor } from '../../app/roles'
import { safeNext, staffLogin } from '../../lib/auth'
import { errorMessage } from '../../lib/errors'
import { AuthLayout } from './AuthLayout'
import { PasskeyButton } from './PasskeyButton'
import { useConfig } from '../../lib/config'

/** Staff and partner sign-in: email + password (POST /auth/staff/login). */
export default function StaffSignIn() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const { config } = useConfig()
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  async function submit(e: FormEvent) {
    e.preventDefault()
    setError(null)
    if (!email.trim() || !password) {
      setError(t('auth.credentialsRequired'))
      return
    }
    setBusy(true)
    try {
      const s = await staffLogin(email.trim(), password)
      navigate(safeNext(params.get('next')) ?? homeFor(s.user.role), { replace: true })
    } catch (err) {
      setError(errorMessage(t, err))
      setBusy(false)
    }
  }

  return (
    <AuthLayout
      hero="staff"
      title={t('auth.staffTitle')}
      subtitle={t('auth.staffSubtitle')}
      notice={
        params.get('expired') === '1' ? (
          <p role="status" className="mb-4 rounded-xl bg-navy-50 px-3 py-2.5 text-sm text-navy-800">
            {t('auth.sessionEnded')}
          </p>
        ) : null
      }
      footer={
        <Link to="/signin" className="font-medium text-slate-600 underline underline-offset-2 hover:text-slate-900">
          {t('auth.customerLink')}
        </Link>
      }
    >
      <form onSubmit={submit} noValidate>
        <Field label={t('auth.emailLabel')}>
          {(p) => <TextInput {...p} type="email" autoComplete="username" value={email} onChange={(e) => setEmail(e.target.value)} autoFocus />}
        </Field>
        <Field label={t('auth.passwordLabel')}>
          {(p) => <SecretInput {...p} autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} />}
        </Field>
        <FormError>{error}</FormError>
        <Button type="submit" block busy={busy}>
          {busy ? t('auth.signingIn') : t('auth.signIn')}
        </Button>
        {config.auth.email && (
          <p className="mt-3 text-sm">
            <Link to="/forgot" className="font-semibold text-brand-800 underline underline-offset-2">
              {t('email.forgot')}
            </Link>
          </p>
        )}
        <PasskeyButton />
      </form>
    </AuthLayout>
  )
}
