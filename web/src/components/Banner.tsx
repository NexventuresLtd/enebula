import type { ComponentType, ReactNode } from 'react'
import { TriangleAlert } from 'lucide-react'
import { cn } from '../lib/cn'

/** A message above a page's content with what to do about it: `warning` needs something from the reader, `info` offers something. */
export function Banner({ title, children, action, icon: Icon = TriangleAlert, tone = 'warning', role = 'status' }: { title: ReactNode; children?: ReactNode; action?: ReactNode; icon?: ComponentType<{ className?: string }>; tone?: 'warning' | 'info'; role?: 'status' | 'note' }) {
  return (
    <div role={role} className={cn('mb-4 flex animate-rise flex-wrap items-center gap-x-4 gap-y-3 rounded-tile p-4 text-sm text-navy-900 sm:px-5 xl:mb-5', tone === 'warning' ? 'bg-butter' : 'bg-sky')}>
      <span aria-hidden="true" className="inline-flex size-11 shrink-0 items-center justify-center rounded-full bg-white/70">
        <Icon className="size-5" />
      </span>
      <div className="min-w-0 flex-1 basis-56">
        <p className="font-display text-base font-semibold">{title}</p>
        {children && <p className="mt-0.5 text-slate-700">{children}</p>}
      </div>
      {action && <div className="flex flex-wrap gap-2">{action}</div>}
    </div>
  )
}
