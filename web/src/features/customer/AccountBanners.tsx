import { useState } from 'react'
import { useTranslation } from './i18n'
import { useAuth } from '../../app/auth.store'
import { Button, ButtonLink } from '../../components/Button'

/**
 * Shown to a signed-in customer whose phone number is not verified yet: an account made with a
 * password cannot start a charging session until a top-up was paid from its own number. It
 * disappears when the user is re-read after such a top-up (see TopUp).
 */
export function VerifyBanner({ withLink = true }: { withLink?: boolean }) {
  const { t } = useTranslation()
  const unverified = useAuth((s) => s.user?.role === 'customer' && s.user.phone_verified === false)
  if (!unverified) return null
  return (
    <div role="status" className="mb-4 rounded-lg border border-warning-600 bg-warning-50 px-3 py-3 text-sm text-warning-800">
      <p className="font-semibold">{t('verify.banner')}</p>
      <p className="mt-1">{t('verify.bannerHint')}</p>
      {withLink && (
        <ButtonLink to="/wallet/topup" variant="outline" size="sm" className="mt-2">
          {t('verify.topUpNow')}
        </ButtonLink>
      )}
    </div>
  )
}

const DISMISSED_KEY = 'ebc.setPasswordPrompt.dismissed'

function wasDismissed(): boolean {
  try {
    return sessionStorage.getItem(DISMISSED_KEY) === '1'
  } catch {
    return false
  }
}

/** Offered to an account that has no password yet (it signed in with a code): a dismissible prompt to set one. */
export function SetPasswordBanner() {
  const { t } = useTranslation()
  const needs = useAuth((s) => s.user?.role === 'customer' && s.user.has_password === false)
  const [dismissed, setDismissed] = useState(wasDismissed)
  if (!needs || dismissed) return null
  return (
    <div role="status" className="mb-4 rounded-lg bg-navy-50 px-3 py-3 text-sm text-navy-800">
      <p className="font-semibold">{t('account.passwordSetTitle')}</p>
      <p className="mt-1">{t('account.passwordPromptShort')}</p>
      <div className="mt-2 flex flex-wrap gap-2">
        <ButtonLink to="/account#password" size="sm">
          {t('account.passwordSetButton')}
        </ButtonLink>
        <Button
          variant="outline"
          size="sm"
          onClick={() => {
            try {
              sessionStorage.setItem(DISMISSED_KEY, '1')
            } catch {
              // storage unavailable: the prompt is hidden for this visit only
            }
            setDismissed(true)
          }}
        >
          {t('account.dismiss')}
        </Button>
      </div>
    </div>
  )
}
