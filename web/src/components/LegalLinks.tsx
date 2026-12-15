import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { FileText, ShieldCheck } from 'lucide-react'
import { cn } from '../lib/cn'
import { focusRing } from './Button'

/** Links to the public Terms and Privacy pages; `icons` where there is no room for the words. */
export function LegalLinks({ className, inverse, icons }: { className?: string; inverse?: boolean; icons?: boolean }) {
  const { t } = useTranslation()
  if (icons)
    return (
      <nav aria-label={t('account.legal')} className={cn('flex flex-col items-center', className)}>
        {(
          [
            ['/terms', t('account.terms'), FileText],
            ['/privacy', t('account.privacy'), ShieldCheck],
          ] as const
        ).map(([to, label, Icon]) => (
          <Link key={to} to={to} aria-label={label} title={label} className={cn('inline-flex size-11 items-center justify-center rounded-full text-slate-600 transition-colors hover:bg-canvas hover:text-navy-900', focusRing)}>
            <Icon aria-hidden="true" className="size-5" />
          </Link>
        ))}
      </nav>
    )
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
