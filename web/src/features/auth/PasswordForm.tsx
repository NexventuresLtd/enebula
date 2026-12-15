import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '../../components/Button'
import { Field } from '../../components/Field'
import { FormError } from '../../components/FormError'
import { SecretInput } from '../../components/SecretInput'
import { ApiError } from '../../lib/api'
import { PASSWORD_MIN_CHARS, changePassword } from '../../lib/auth'
import { errorMessage } from '../../lib/errors'

type Where = 'current' | 'next' | 'form'
interface Failure {
  where: Where
  message: string
}

const CURRENT_CODES = new Set(['invalid_current_password', 'current_password_required'])
const NEXT_CODES = new Set(['password_too_short', 'password_too_long', 'password_is_phone', 'password_too_common', 'password_unchanged'])

/**
 * Sets or changes the customer's password (POST /auth/password). `askCurrent` adds the
 * current (or temporary) password; without it the account has no password yet. On success
 * the API ends every other session and answers with a fresh one, which `changePassword`
 * stores, then `onSaved` runs. Passwords are kept only in this form's state and cleared
 * after a failed attempt.
 */
export function PasswordForm({
  askCurrent,
  currentLabel,
  submitLabel,
  onSaved,
}: {
  askCurrent: boolean
  /** The label of the current-password field ("Current password" or "Temporary password"). */
  currentLabel?: string
  submitLabel?: string
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [again, setAgain] = useState('')
  const [failure, setFailure] = useState<(Failure & { seq: number }) | null>(null)
  const [busy, setBusy] = useState(false)
  const seq = useRef(0)
  const currentRef = useRef<HTMLInputElement>(null)
  const nextRef = useRef<HTMLInputElement>(null)

  // The first error gets the focus.
  useEffect(() => {
    if (!failure) return
    ;(failure.where === 'current' && askCurrent ? currentRef : nextRef).current?.focus()
  }, [failure, askCurrent])

  const fail = (where: Where, message: string) => setFailure({ where, message, seq: ++seq.current })

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (busy) return
    setFailure(null)
    if (askCurrent && current === '') return fail('current', t('auth.currentPasswordRequired'))
    if (next === '') return fail('next', t('auth.newPasswordRequired'))
    if ([...next].length < PASSWORD_MIN_CHARS) return fail('next', t('errors.password_too_short'))
    if (next !== again) return fail('next', t('auth.passwordMismatch'))
    setBusy(true)
    try {
      await changePassword(next, askCurrent ? current : undefined)
      setCurrent('')
      setNext('')
      setAgain('')
      onSaved()
    } catch (err) {
      const code = err instanceof ApiError ? err.code : ''
      if (CURRENT_CODES.has(code)) {
        setCurrent('')
        fail('current', errorMessage(t, err))
      } else if (NEXT_CODES.has(code)) {
        setNext('')
        setAgain('')
        fail('next', errorMessage(t, err))
      } else {
        setCurrent('')
        setNext('')
        setAgain('')
        fail('form', errorMessage(t, err))
      }
    } finally {
      setBusy(false)
    }
  }

  const err = (w: Where) => (failure?.where === w ? failure.message : undefined)
  return (
    <form onSubmit={submit} method="post" noValidate>
      {askCurrent && (
        <Field label={currentLabel ?? t('auth.currentPasswordLabel')} error={err('current')}>
          {(p) => <SecretInput {...p} ref={currentRef} autoComplete="current-password" value={current} onChange={(e) => setCurrent(e.target.value)} />}
        </Field>
      )}
      <Field label={t('auth.newPasswordLabel')} hint={t('auth.passwordPolicyHint')} error={err('next')}>
        {(p) => <SecretInput {...p} ref={nextRef} autoComplete="new-password" value={next} onChange={(e) => setNext(e.target.value)} />}
      </Field>
      <Field label={t('auth.confirmPasswordLabel')}>
        {(p) => <SecretInput {...p} autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)} />}
      </Field>
      <FormError>{err('form')}</FormError>
      <Button type="submit" block busy={busy}>
        {busy ? t('auth.savingPassword') : (submitLabel ?? t('auth.savePassword'))}
      </Button>
    </form>
  )
}
