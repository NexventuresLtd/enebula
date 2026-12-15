import type { ComponentType } from 'react'
import { cn } from '../lib/cn'

export type TileTone = 'brand' | 'azure' | 'navy' | 'warning' | 'danger' | 'neutral' | 'inverse'

const TONES: Record<TileTone, string> = {
  brand: 'bg-brand-50 text-brand-700 ring-brand-600/15',
  azure: 'bg-azure-50 text-azure-700 ring-azure-600/15',
  navy: 'bg-navy-50 text-navy-700 ring-navy-700/10',
  warning: 'bg-warning-50 text-warning-800 ring-warning-600/20',
  danger: 'bg-danger-50 text-danger-700 ring-danger-600/15',
  neutral: 'bg-slate-100 text-slate-600 ring-slate-500/10',
  inverse: 'bg-white/10 text-white ring-white/15',
}

const SIZES = { sm: 'size-8 rounded-lg [&>svg]:size-4', md: 'size-10 rounded-xl [&>svg]:size-5', lg: 'size-14 rounded-2xl [&>svg]:size-7' } as const

/** An icon on a soft tile. Decorative: the words beside it carry the meaning. */
export function IconTile({ icon: Icon, tone = 'brand', size = 'md', className }: { icon: ComponentType<{ className?: string }>; tone?: TileTone; size?: keyof typeof SIZES; className?: string }) {
  return (
    <span aria-hidden="true" className={cn('inline-flex shrink-0 items-center justify-center ring-1 ring-inset', SIZES[size], TONES[tone], className)}>
      <Icon />
    </span>
  )
}
