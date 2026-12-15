import { cn } from '../lib/cn'

/** A dot with a spreading ring: the figure beside it updates by itself. */
export function LiveDot({ className }: { className?: string }) {
  return <span aria-hidden="true" className={cn('inline-block size-2 shrink-0 animate-live rounded-full bg-brand-600', className)} />
}
