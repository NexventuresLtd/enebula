import type { HTMLAttributes, ReactNode } from 'react'
import { cn } from '../lib/cn'

/** The glass surface every block of content sits on. `lift` for a card that is itself a link or button. */
export function Card({ className, lift, children, ...rest }: HTMLAttributes<HTMLDivElement> & { lift?: boolean; children: ReactNode }) {
  return (
    <div className={cn('glass-card rounded-2xl p-5', lift && 'transition-[transform,box-shadow] duration-200 ease-out-soft hover:-translate-y-0.5 hover:shadow-lift', className)} {...rest}>
      {children}
    </div>
  )
}

/** Small uppercase section header with an optional count. */
export function SectionHeader({ children, count, as: Tag = 'h2' }: { children: ReactNode; count?: ReactNode; as?: 'h2' | 'h3' }) {
  return (
    <div className="mt-8 mb-3 flex min-h-6 items-center gap-2 first:mt-0">
      <Tag className="text-xs font-semibold uppercase tracking-wider text-slate-600">{children}</Tag>
      {count !== undefined && <span className="tabular rounded-full bg-navy-100 px-2 py-0.5 text-xs font-semibold text-navy-800">{count}</span>}
    </div>
  )
}
