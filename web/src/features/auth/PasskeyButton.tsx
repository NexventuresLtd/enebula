import { useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { Fingerprint } from 'lucide-react'
import { homeFor } from '../../app/roles'
import { Button } from '../../components/Button'
import { FormError } from '../../components/FormError'
import { safeNext } from '../../lib/auth'
import { useConfig } from '../../lib/config'
import { errorMessage } from '../../lib/errors'
import { isCancelled, passkeyLogin, passkeysSupported } from '../../lib/webauthn'

/** "Sign in with a passkey", on every sign-in form when the API and the browser both can. */
export function PasskeyButton() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const { config } = useConfig()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  if (!config.auth.passkey || !passkeysSupported()) return null

  async function signIn() {
    setError(null)
    setBusy(true)
    try {
      const s = await passkeyLogin()
      navigate(safeNext(params.get('next')) ?? homeFor(s.user.role), { replace: true })
    } catch (err) {
      if (!isCancelled(err)) setError(errorMessage(t, err))
      setBusy(false)
    }
  }

  return (
    <div className="mt-3">
      <FormError>{error}</FormError>
      <Button variant="outline" block busy={busy} onClick={() => void signIn()}>
        <Fingerprint aria-hidden="true" />
        {t('passkey.signIn')}
      </Button>
    </div>
  )
}
