import { createContext, useContext } from 'react'

export type ToastTone = 'success' | 'error' | 'info'

export interface ToastInput {
  message: string
  tone?: ToastTone
  /** ms; 0 keeps it until dismissed. Default 5000. */
  duration?: number
}

export interface ToastApi {
  show: (t: ToastInput) => void
}

export const ToastContext = createContext<ToastApi | null>(null)

/** Shows a short notice in the app's live region. */
export function useToast(): ToastApi {
  const ctx = useContext(ToastContext)
  if (!ctx) throw new Error('useToast must be used inside <ToastProvider>')
  return ctx
}
