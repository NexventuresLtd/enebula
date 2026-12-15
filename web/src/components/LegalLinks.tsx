import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { cn } from '../lib/cn'
import { focusRing } from './Button'

/** Links to the public Terms and Privacy pages. */
export function LegalLinks({ className, inverse }: { className?: string; inverse?: boolean }) {
  const { t } = useTranslation()
  const link = cn('rounded underline-offset-4 hover:underline', inverse ? 'text-slate-300 hover:text-white' : 'text-slate-600 hover:text-slate-900', focusRing)
  return (
    <nav aria-label={t('account.legal')} className={cn('flex flex-wrap gap-x-4 gap-y-1 text-sm', className)}>
      <Link to="/terms" className={link}>
        {t('account.terms')}
      </Link>
      <Link to="/privacy" className={link}>
        {t('account.privacy')}
      </Link>
    </nav>
  )
}
