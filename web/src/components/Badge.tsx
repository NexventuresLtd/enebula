import type { HTMLAttributes, ReactNode } from 'react'
import { cn } from '../lib/cn'

export type BadgeTone = 'success' | 'brand' | 'warning' | 'danger' | 'neutral' | 'info'

const TONES: Record<BadgeTone, string> = {
  success: 'bg-brand-50 text-brand-800',
  brand: 'bg-brand-700 text-white',
  warning: 'bg-warning-50 text-warning-800',
  danger: 'bg-danger-50 text-danger-700',
  neutral: 'bg-slate-100 text-slate-600',
  info: 'bg-navy-50 text-navy-800',
}

/** Status pill (Available / In use / Fault / Offline / Charging …). */
export function Badge({ tone = 'neutral', children, className, ...rest }: { tone?: BadgeTone; children: ReactNode; className?: string } & HTMLAttributes<HTMLSpanElement>) {
  return (
    <span className={cn('inline-flex items-center rounded-full px-2.5 py-0.5 text-xs font-semibold uppercase tracking-wide', TONES[tone], className)} {...rest}>
      {children}
    </span>
  )
}
