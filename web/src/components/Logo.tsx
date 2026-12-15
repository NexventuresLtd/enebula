import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { cn } from '../lib/cn'
import { focusRing } from './Button'

/** The brand mark and wordmark, linking home. `inverse` for dark backgrounds, `mark` for the mark alone, `compact` for the mark alone on a phone. */
export function Logo({ to = '/', inverse, mark, compact, className }: { to?: string; inverse?: boolean; mark?: boolean; compact?: boolean; className?: string }) {
  const { t } = useTranslation()
  return (
    <Link to={to} aria-label={t('app.home')} className={cn('group inline-flex items-center gap-2 rounded-md', focusRing, className)}>
      <img src="/brand/icon-64.png" alt="" width={40} height={40} className={cn(mark ? 'size-11' : 'size-9 transition-transform duration-300 ease-out-soft group-hover:scale-105', inverse && 'rounded-full bg-white')} />
      {!mark && <span className={cn(compact && 'max-sm:hidden', 'font-display text-lg font-semibold tracking-tight whitespace-nowrap sm:text-xl', inverse ? 'text-white' : 'text-navy-900')}>
        Enebula <span className={inverse ? 'text-brand-400' : 'text-brand-700'}>Charge</span>
      </span>}
    </Link>
  )
}
