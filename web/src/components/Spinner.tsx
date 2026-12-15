import { cn } from '../lib/cn'

/** A small busy indicator for buttons and full-screen boot only (lists use Skeleton). */
export function Spinner({ className }: { className?: string }) {
  return (
    <span
      aria-hidden="true"
      className={cn('inline-block animate-spin rounded-full border-2 border-current border-r-transparent', className ?? 'size-5')}
    />
  )
}
