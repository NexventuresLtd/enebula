import { useEffect, useId, useRef, type FormEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'
import { focusRing } from './Button'
import { CloseIcon } from './icons'
import { cn } from '../lib/cn'

const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

export interface BottomSheetProps {
  open: boolean
  title: ReactNode
  onClose: () => void
  children: ReactNode
  /** Pinned under the scrolling content (the primary action). */
  footer?: ReactNode
  /** Makes the sheet a form: the body and the footer sit in one <form>, so Enter submits. */
  onSubmit?: (e: FormEvent<HTMLFormElement>) => void
}

/**
 * A modal sheet that rises from the bottom edge on a phone and sits centred
 * on a wide screen. role=dialog, labelled by its title; focus moves to the
 * title on open, Tab stays inside, Esc, the close button and the backdrop
 * close it, and focus returns to what opened it. The page behind does not
 * scroll. It slides in once; prefers-reduced-motion turns that off (theme.css).
 */
export function BottomSheet({ open, title, onClose, children, footer, onSubmit }: BottomSheetProps) {
  const { t } = useTranslation()
  const titleId = useId()
  const panel = useRef<HTMLDivElement>(null)
  const heading = useRef<HTMLHeadingElement>(null)
  const onCloseRef = useRef(onClose)
  useEffect(() => {
    onCloseRef.current = onClose
  })

  useEffect(() => {
    if (!open) return
    const opener = document.activeElement as HTMLElement | null
    heading.current?.focus()
    const overflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    return () => {
      document.body.style.overflow = overflow
      opener?.focus?.()
    }
  }, [open])

  if (!open) return null

  function onKeyDown(e: React.KeyboardEvent) {
    if (e.key === 'Escape') {
      e.stopPropagation()
      onCloseRef.current()
      return
    }
    if (e.key !== 'Tab' || !panel.current) return
    const nodes = Array.from(panel.current.querySelectorAll<HTMLElement>(FOCUSABLE))
    if (nodes.length === 0) return
    const first = nodes[0]!
    const last = nodes[nodes.length - 1]!
    const active = document.activeElement
    if (e.shiftKey && (active === first || active === heading.current)) {
      e.preventDefault()
      last.focus()
    } else if (!e.shiftKey && active === last) {
      e.preventDefault()
      first.focus()
    }
  }

  return createPortal(
    <div
      className="fixed inset-0 z-50 flex items-end justify-center bg-navy-950/45 backdrop-blur-sm animate-fade md:items-center md:p-4"
      onMouseDown={(e) => e.target === e.currentTarget && onCloseRef.current()}
    >
      <div
        ref={panel}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        onKeyDown={onKeyDown}
        className="flex max-h-[90dvh] w-full max-w-md animate-sheet flex-col rounded-t-3xl bg-white shadow-lift md:rounded-2xl"
      >
        <div className="flex items-center justify-between gap-3 border-b border-slate-200 px-5 py-3">
          <h2 id={titleId} ref={heading} tabIndex={-1} className="text-lg font-semibold text-navy-900 focus:outline-none">
            {title}
          </h2>
          <button
            type="button"
            onClick={() => onCloseRef.current()}
            aria-label={t('common.close')}
            className={cn('inline-flex size-11 items-center justify-center rounded-xl text-slate-600 transition-colors hover:bg-slate-100', focusRing)}
          >
            <CloseIcon className="size-6" />
          </button>
        </div>
        <Body onSubmit={onSubmit}>
          <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">{children}</div>
          {footer && <div className="border-t border-slate-200 px-5 pt-3 pb-[max(0.75rem,env(safe-area-inset-bottom))]">{footer}</div>}
        </Body>
      </div>
    </div>,
    document.body,
  )
}

/** The scrolling content and footer, inside a <form> when the sheet submits. */
function Body({ onSubmit, children }: { onSubmit?: (e: FormEvent<HTMLFormElement>) => void; children: ReactNode }) {
  const cls = 'flex min-h-0 flex-1 flex-col'
  return onSubmit ? (
    <form onSubmit={onSubmit} noValidate className={cls}>
      {children}
    </form>
  ) : (
    <div className={cls}>{children}</div>
  )
}
