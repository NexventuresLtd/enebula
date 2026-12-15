import type { ComponentType, ReactNode } from 'react'
import { Inbox } from 'lucide-react'
import { IconTile } from './IconTile'

/** What a list or page shows when there is nothing to show. */
export function EmptyState({ title, description, action, icon = Inbox }: { icon?: ComponentType<{ className?: string }>; title: ReactNode; description?: ReactNode; action?: ReactNode }) {
  return (
    <div className="animate-fade rounded-2xl border border-dashed border-slate-300 bg-white/60 px-6 py-10 text-center">
      <IconTile icon={icon} tone="neutral" size="lg" className="mb-4" />
      <p className="text-base font-semibold text-slate-800">{title}</p>
      {description && <p className="mx-auto mt-1 max-w-sm text-sm text-slate-600">{description}</p>}
      {action && <div className="mt-4 flex justify-center">{action}</div>}
    </div>
  )
}
