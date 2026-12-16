import { useTranslation } from 'react-i18next'
import { cn } from '../lib/cn'
import { focusRing } from './Button'

/** The credit at the foot of every screen: who built and runs the platform. */
export function PoweredBy({ className, inverse }: { className?: string; inverse?: boolean }) {
  const { t } = useTranslation()
  return (
    <p className={cn('text-center text-xs', inverse ? 'text-slate-300' : 'text-slate-600', className)}>
      {t('common.poweredBy')}{' '}
      <a
        href="https://nexventures.net"
        target="_blank"
        rel="noopener noreferrer"
        className={cn('rounded font-semibold underline-offset-4 hover:underline', inverse ? 'text-white' : 'text-brand-800', focusRing)}
      >
        NexVentures Ltd
      </a>
    </p>
  )
}
