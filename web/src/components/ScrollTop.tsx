import { ArrowUp } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '../lib/cn'
import { still } from '../lib/motion'
import { focusRing } from './Button'

/** Back to the top, inside a ring that shows how far down the page the reader is. Only there once the page is scrolled. */
export function ScrollTop({ show, className }: { show: boolean; className?: string }) {
  const { t } = useTranslation()
  if (!show) return null
  return (
    <button
      type="button"
      aria-label={t('common.backToTop')}
      onClick={() => {
        window.scrollTo({ top: 0, behavior: still() ? 'auto' : 'smooth' })
        document.getElementById('main')?.focus({ preventScroll: true })
      }}
      className={cn('fixed z-30 flex size-12 animate-pop items-center justify-center rounded-full bg-navy-900 text-white shadow-lift transition-transform duration-200 hover:-translate-y-1 print:hidden', focusRing, className)}
    >
      <svg aria-hidden="true" viewBox="0 0 48 48" className="absolute inset-0 -rotate-90" fill="none" strokeWidth="3">
        <circle cx="24" cy="24" r="21" className="stroke-white/15" />
        <circle cx="24" cy="24" r="21" className="stroke-brand-400" strokeLinecap="round" pathLength={1} strokeDasharray="1" style={{ strokeDashoffset: 'calc(1 - var(--scroll, 0))' }} />
      </svg>
      <ArrowUp aria-hidden="true" className="relative size-5" />
    </button>
  )
}
