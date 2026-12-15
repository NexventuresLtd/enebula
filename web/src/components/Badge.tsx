import type { HTMLAttributes, ReactNode } from 'react'
import { cn } from '../lib/cn'

export type BadgeTone = 'success' | 'brand' | 'warning' | 'danger' | 'neutral' | 'info'

const TONES: Record<BadgeTone, string> = {
  success: 'bg-brand-50 text-brand-800 ring-brand-600/20',
  brand: 'bg-brand-700 text-white ring-brand-800/40',
  warning: 'bg-warning-50 text-warning-800 ring-warning-600/25',
  danger: 'bg-danger-50 text-danger-700 ring-danger-600/20',
  neutral: 'bg-slate-100 text-slate-600 ring-slate-500/20',
  info: 'bg-navy-50 text-navy-800 ring-navy-700/15',
}

/** Status pill (Available / In use / Fault / Offline / Charging …). */
export function Badge({ tone = 'neutral', children, className, ...rest }: { tone?: BadgeTone; children: ReactNode; className?: string } & HTMLAttributes<HTMLSpanElement>) {
  return (
    <span className={cn('inline-flex items-center rounded-full px-2.5 py-0.5 text-xs font-semibold uppercase tracking-wide ring-1 ring-inset', TONES[tone], className)} {...rest}>
      {children}
    </span>
  )
}
