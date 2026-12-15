import type { ReactNode } from 'react'

/** The one inline error line under a form (announced when it appears). */
export function FormError({ children }: { children?: ReactNode }) {
  if (!children) return null
  return (
    <div role="alert" className="my-3 rounded-lg bg-danger-50 px-3 py-2.5 text-sm text-danger-700">
      {children}
    </div>
  )
}
