import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { cn } from '../lib/cn'
import { focusRing } from './Button'

/** The brand mark and wordmark, linking home. `inverse` for dark backgrounds. */
export function Logo({ to = '/', inverse, className }: { to?: string; inverse?: boolean; className?: string }) {
  const { t } = useTranslation()
  return (
    <Link to={to} aria-label={t('app.home')} className={cn('group inline-flex items-center gap-2 rounded-md', focusRing, className)}>
      <img src="/brand/icon-64.png" alt="" width={32} height={32} className={cn('size-8 transition-transform duration-300 ease-out-soft group-hover:scale-105', inverse && 'rounded-full bg-white')} />
      <span className={cn('text-base font-bold tracking-tight whitespace-nowrap sm:text-lg', inverse ? 'text-white' : 'text-navy-900')}>
        Enebula <span className={inverse ? 'text-brand-400' : 'text-brand-700'}>Charge</span>
      </span>
    </Link>
  )
}
