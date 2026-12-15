import type { ReactNode } from 'react'
import { cn } from '../lib/cn'

/**
 * A big figure with its label above and its unit after it in smaller, muted
 * text ("AVAILABLE TO CHARGE / 10,500 RWF"). Numbers are tabular.
 */
export function Kpi({ label, value, unit, className }: { label: ReactNode; value: ReactNode; unit?: ReactNode; className?: string }) {
  return (
    <div className={className}>
      <p className="text-xs font-semibold uppercase tracking-wider text-slate-500">{label}</p>
      <p className={cn('tabular mt-1 text-3xl font-bold text-navy-900')}>
        {value}
        {unit && (
          <>
            {' '}
            <span className="text-base font-medium text-slate-500">{unit}</span>
          </>
        )}
      </p>
    </div>
  )
}
