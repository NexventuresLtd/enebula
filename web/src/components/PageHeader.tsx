import type { ReactNode } from 'react'

/** The page's one h1, with optional actions on the right. */
export function PageHeader({ title, actions, subtitle }: { title: ReactNode; subtitle?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="mb-7 flex flex-wrap items-end justify-between gap-x-6 gap-y-4 md:mb-9">
      <div className="min-w-0">
        <h1 className="text-3xl leading-tight font-semibold tracking-tight text-balance text-navy-900 md:text-4xl xl:text-[2.75rem]">{title}</h1>
        {subtitle && <p className="mt-2 max-w-prose text-sm text-slate-600 md:text-base">{subtitle}</p>}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  )
}
