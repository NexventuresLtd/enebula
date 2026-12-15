import { Link, useLocation, useNavigate } from 'react-router'
import { useTranslation } from './i18n'
import { focusRing } from '../../components/Button'
import { cn } from '../../lib/cn'
import { ArrowLeftIcon } from './icons'

/** A way back: one step back in the history when there is one (the map keeps its filters), else to `to`. */
export function BackLink({ to = '/', label }: { to?: string; label?: string }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const location = useLocation()
  return (
    <Link
      to={to}
      onClick={(e) => {
        if (location.key !== 'default') {
          e.preventDefault()
          void navigate(-1)
        }
      }}
      className={cn('mb-3 inline-flex min-h-11 items-center gap-1.5 rounded-lg pr-3 text-sm font-semibold text-brand-800 hover:underline', focusRing)}
    >
      <ArrowLeftIcon className="size-5" />
      {label ?? t('station.backToMap')}
    </Link>
  )
}
