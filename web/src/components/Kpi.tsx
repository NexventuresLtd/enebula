import type { ReactNode } from 'react'
import { cn } from '../lib/cn'

/**
 * A big figure with its label above and its unit after it in smaller, muted
 * text ("AVAILABLE TO CHARGE / 10,500 RWF"). Numbers are tabular. `inverse`
 * for the dark brand panel.
 */
export function Kpi({ label, value, unit, inverse, className }: { label: ReactNode; value: ReactNode; unit?: ReactNode; inverse?: boolean; className?: string }) {
  return (
    <div className={className}>
      <p className={cn('text-xs font-semibold uppercase tracking-wider', inverse ? 'text-slate-200' : 'text-slate-600')}>{label}</p>
      <p className={cn('tabular mt-1.5 text-3xl leading-tight font-bold tracking-tight', inverse ? 'text-white' : 'text-navy-900')}>
        {value}
        {unit && (
          <>
            {' '}
            <span className={cn('text-base font-medium tracking-normal', inverse ? 'text-slate-200' : 'text-slate-600')}>{unit}</span>
          </>
        )}
      </p>
    </div>
  )
}
