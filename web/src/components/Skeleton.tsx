import { useTranslation } from 'react-i18next'
import { cn } from '../lib/cn'

/** A grey placeholder block in the shape of the content being loaded. */
export function Skeleton({ className }: { className?: string }) {
  return <div aria-hidden="true" className={cn('animate-shimmer rounded-lg bg-linear-to-r from-navy-100 via-white to-navy-100 bg-[length:200%_100%]', className ?? 'h-4 w-full')} />
}

/** A labelled loading block: screen readers hear "Loading…". */
export function LoadingBlock({ lines = 3, className }: { lines?: number; className?: string }) {
  const { t } = useTranslation()
  return (
    <div role="status" aria-busy="true" className={cn('space-y-3', className)}>
      <span className="sr-only">{t('common.loading')}</span>
      {Array.from({ length: lines }, (_, i) => (
        <Skeleton key={i} className={cn('h-4', i === lines - 1 ? 'w-2/3' : 'w-full')} />
      ))}
    </div>
  )
}
