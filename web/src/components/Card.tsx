import type { HTMLAttributes, ReactNode } from 'react'
import { cn } from '../lib/cn'

/** The white surface every block of content sits on. */
export function Card({ className, children, ...rest }: HTMLAttributes<HTMLDivElement> & { children: ReactNode }) {
  return (
    <div className={cn('rounded-xl border border-slate-200 bg-white p-5 shadow-sm', className)} {...rest}>
      {children}
    </div>
  )
}

/** Small uppercase section header with an optional count. */
export function SectionHeader({ children, count, as: Tag = 'h2' }: { children: ReactNode; count?: ReactNode; as?: 'h2' | 'h3' }) {
  return (
    <div className="mt-6 mb-3 flex items-baseline gap-2 first:mt-0">
      <Tag className="text-xs font-semibold uppercase tracking-wider text-slate-500">{children}</Tag>
      {count !== undefined && <span className="text-xs text-slate-500">{count}</span>}
    </div>
  )
}
