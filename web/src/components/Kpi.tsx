import type { ReactNode } from 'react'
import { cn } from '../lib/cn'

/**
 * A big figure with its label above and its unit after it in smaller text
 * ("Available to charge / 10,500 RWF"). `inverse` for the dark brand panel,
 * `tinted` on a coloured tile, `big` for a screen's main figure.
 */
export function Kpi({ label, value, unit, inverse, tinted, big, className, labelClassName }: { label: ReactNode; value: ReactNode; unit?: ReactNode; inverse?: boolean; tinted?: boolean; big?: boolean; className?: string; labelClassName?: string }) {
  const soft = inverse ? 'text-slate-200' : tinted ? 'text-slate-700' : 'text-slate-600'
  return (
    <div className={className}>
      <p className={cn('text-sm font-medium', soft, labelClassName)}>{label}</p>
      <p className={cn('tabular mt-1 flex flex-wrap items-baseline gap-x-2 font-display leading-tight font-semibold tracking-tight', big ? 'text-5xl md:text-6xl' : 'text-3xl xl:text-4xl', inverse ? 'text-white' : 'text-navy-900')}>
        {value}
        {unit && (
          <>
            {' '}
            <span className={cn('leading-none font-medium tracking-normal', big ? 'text-xl' : 'text-base', soft)}>{unit}</span>
          </>
        )}
      </p>
    </div>
  )
}
