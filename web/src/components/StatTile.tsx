import type { ComponentType, ReactNode } from 'react'
import { cn } from '../lib/cn'
import { ArrowLink } from './ArrowLink'
import { Card, type Tint } from './Card'
import { Kpi } from './Kpi'
import { Sparkline } from './Sparkline'

export interface StatTileProps {
  icon?: ComponentType<{ className?: string }>
  tint?: Tint
  label: ReactNode
  value: ReactNode
  unit?: ReactNode
  /** Says exactly what the figure counts. */
  hint?: ReactNode
  aside?: ReactNode
  /** The last days, oldest first, as a line along the bottom. */
  trend?: number[]
  /** The page with the detail, as a round arrow in the corner. */
  to?: string
  toLabel?: string
  className?: string
}

/** One figure on a dashboard, on its own coloured tile. */
export function StatTile({ icon: Icon, tint = 'white', label, value, unit, hint, aside, trend, to, toLabel, className }: StatTileProps) {
  const tinted = tint !== 'white'
  const corner = aside ?? (to ? <ArrowLink to={to} label={toLabel ?? ''} plain={!tinted} /> : Icon && <span aria-hidden="true" className={cn('inline-flex size-11 items-center justify-center rounded-full text-navy-900 [&>svg]:size-5', tinted ? 'bg-white/70' : 'bg-canvas')}><Icon /></span>)
  const hasTrend = !!trend && trend.length > 1 && trend.some((v) => v > 0)
  return (
    <Card lift tint={tint} className={cn('relative flex h-full flex-col overflow-hidden', className)}>
      <Kpi tinted={tinted} label={label} value={value} unit={unit} labelClassName={corner ? 'min-h-10 pr-11' : undefined} />
      {corner && <div className="absolute top-4 right-4">{corner}</div>}
      {hint && <p className={cn('mt-2 text-xs leading-5', tinted ? 'text-slate-700' : 'text-slate-600')}>{hint}</p>}
      {hasTrend && <Sparkline values={trend} className="-mx-5 mt-auto -mb-5 h-14 w-[calc(100%+2.5rem)] pt-3 text-navy-700 sm:-mx-6 sm:-mb-6 sm:w-[calc(100%+3rem)]" />}
    </Card>
  )
}
