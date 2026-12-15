import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { CircleAlert, CircleCheck, Info, X } from 'lucide-react'
import { cn } from '../lib/cn'
import { focusRing } from './Button'
import { ToastContext, type ToastInput, type ToastTone } from './toast-context'

interface ToastItem {
  id: number
  message: string
  tone: ToastTone
}

const TONE: Record<ToastTone, { Icon: typeof Info; cls: string }> = {
  success: { Icon: CircleCheck, cls: 'text-brand-700' },
  error: { Icon: CircleAlert, cls: 'text-danger-700' },
  info: { Icon: Info, cls: 'text-azure-700' },
}

/**
 * Toasts live in two always-present live regions: polite for success/info,
 * assertive (role=alert) for errors, so screen readers announce them.
 */
export function ToastProvider({ children }: { children: ReactNode }) {
  const { t } = useTranslation()
  const [items, setItems] = useState<ToastItem[]>([])
  const nextId = useRef(1)
  const timers = useRef(new Map<number, ReturnType<typeof setTimeout>>())

  const dismiss = useCallback((id: number) => {
    setItems((xs) => xs.filter((x) => x.id !== id))
    const tm = timers.current.get(id)
    if (tm) clearTimeout(tm)
    timers.current.delete(id)
  }, [])

  const show = useCallback(
    ({ message, tone = 'info', duration = 5000 }: ToastInput) => {
      const id = nextId.current++
      setItems((xs) => [...xs, { id, message, tone }])
      if (duration > 0) timers.current.set(id, setTimeout(() => dismiss(id), duration))
    },
    [dismiss],
  )

  useEffect(() => {
    const map = timers.current
    return () => map.forEach((tm) => clearTimeout(tm))
  }, [])

  const api = useMemo(() => ({ show }), [show])

  const render = (tones: ToastTone[]) =>
    items
      .filter((i) => tones.includes(i.tone))
      .map((i) => {
        const { Icon, cls } = TONE[i.tone]
        return (
        <div key={i.id} className="glass pointer-events-auto flex animate-toast items-center gap-3 rounded-2xl p-3 text-slate-900">
          <Icon aria-hidden="true" className={cn('size-5 shrink-0', cls)} />
          <p className="flex-1 text-sm font-medium">{i.message}</p>
          <button type="button" onClick={() => dismiss(i.id)} className={cn('-m-2 flex size-11 shrink-0 items-center justify-center rounded-xl text-slate-600 hover:text-slate-900', focusRing)} aria-label={t('common.dismiss')}>
            <X aria-hidden="true" className="size-4" />
          </button>
        </div>
        )
      })

  return (
    <ToastContext.Provider value={api}>
      {children}
      <section aria-label={t('toast.region')} className="pointer-events-none fixed inset-x-0 bottom-20 z-50 mx-auto flex max-w-sm flex-col gap-2 px-4 md:bottom-4">
        <div role="status" aria-live="polite" className="flex flex-col gap-2">
          {render(['success', 'info'])}
        </div>
        <div role="alert" aria-live="assertive" className="flex flex-col gap-2">
          {render(['error'])}
        </div>
      </section>
    </ToastContext.Provider>
  )
}
