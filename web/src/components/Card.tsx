import type { HTMLAttributes, ReactNode } from 'react'
import { cn } from '../lib/cn'

export type Tint = 'white' | 'mint' | 'butter' | 'lilac' | 'sky' | 'blush'

const TINTS: Record<Tint, string> = { white: 'glass-card', mint: 'bg-mint', butter: 'bg-butter', lilac: 'bg-lilac', sky: 'bg-sky', blush: 'bg-blush' }

/** The surface every block of content sits on. `tint` for a coloured tile; `lift` for one that answers to the pointer. */
export function Card({ className, lift, tint = 'white', children, ...rest }: HTMLAttributes<HTMLDivElement> & { lift?: boolean; tint?: Tint; children: ReactNode }) {
  return (
    <div className={cn('rounded-tile p-5 sm:p-6', TINTS[tint], lift && 'transition-[transform,box-shadow] duration-300 ease-out-soft hover:-translate-y-1 hover:shadow-lift', className)} {...rest}>
      {children}
    </div>
  )
}

/** A section's title with an optional count and something on its right. */
export function SectionHeader({ children, count, aside, as: Tag = 'h2' }: { children: ReactNode; count?: ReactNode; aside?: ReactNode; as?: 'h2' | 'h3' }) {
  return (
    <div className="mt-10 mb-4 flex min-h-8 flex-wrap items-center gap-x-3 gap-y-2 first:mt-0">
      <Tag className="text-xl font-semibold tracking-tight text-navy-900 md:text-2xl">{children}</Tag>
      {count !== undefined && <span className="tabular rounded-full bg-navy-900/8 px-2.5 py-0.5 font-display text-sm font-semibold text-navy-800">{count}</span>}
      {aside && <div className="ml-auto">{aside}</div>}
    </div>
  )
}
