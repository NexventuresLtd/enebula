import type { ReactNode } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { safeNext } from '../../lib/auth'

/** What every customer sign-in mode shares: the "why am I here" notice and the staff link under the card. */
export function useSignInChrome(): { notice: ReactNode; footer: ReactNode } {
  const { t } = useTranslation()
  const [params] = useSearchParams()
  const expired = params.get('expired') === '1'
  // A charger's QR sticker (or the map) led here: say what the sign-in is for.
  const toCharge = /^\/(charge\/|stations\/[^/]+\/charge(\/|\?|$))/.test(safeNext(params.get('next')) ?? '')
  const notice =
    expired || toCharge ? (
      <p role="status" className="mb-4 rounded-lg bg-navy-50 px-3 py-2.5 text-sm text-navy-800">
        {expired ? t('auth.sessionEnded') : t('auth.signInToCharge')}
      </p>
    ) : null
  const footer = (
    <Link to="/staff/signin" className="font-medium text-slate-600 underline underline-offset-2 hover:text-slate-900">
      {t('auth.staffLink')}
    </Link>
  )
  return { notice, footer }
}
