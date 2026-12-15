import type { ComponentType, ReactNode } from 'react'
import { cn } from '../lib/cn'
import { Card } from './Card'
import { IconTile, type TileTone } from './IconTile'
import { Kpi } from './Kpi'

/** One figure on a dashboard: icon, label, number, and a line saying exactly what it counts. */
export function StatTile({ icon, tone, label, value, unit, hint, aside, className }: { icon?: ComponentType<{ className?: string }>; tone?: TileTone; label: ReactNode; value: ReactNode; unit?: ReactNode; hint?: ReactNode; aside?: ReactNode; className?: string }) {
  return (
    <Card lift className={cn('relative', className)}>
      <Kpi label={label} value={value} unit={unit} className={icon || aside ? 'pr-14' : undefined} />
      {(icon || aside) && <div className="absolute top-4 right-4">{aside ?? (icon && <IconTile icon={icon} tone={tone} />)}</div>}
      {hint && <p className="mt-2 text-xs text-slate-600">{hint}</p>}
    </Card>
  )
}
