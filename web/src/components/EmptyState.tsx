import type { ComponentType, ReactNode } from 'react'
import { Inbox } from 'lucide-react'

/** What a list or page shows when there is nothing to show. */
export function EmptyState({ title, description, action, icon: Icon = Inbox }: { icon?: ComponentType<{ className?: string }>; title: ReactNode; description?: ReactNode; action?: ReactNode }) {
  return (
    <div className="animate-fade rounded-tile bg-white px-6 py-10 text-center">
      <span aria-hidden="true" className="mb-4 inline-flex size-16 items-center justify-center rounded-full bg-mint text-navy-900">
        <Icon className="size-7" />
      </span>
      <p className="font-display text-lg font-semibold text-navy-900">{title}</p>
      {description && <p className="mx-auto mt-1 max-w-sm text-sm text-slate-600">{description}</p>}
      {action && <div className="mt-4 flex justify-center">{action}</div>}
    </div>
  )
}
