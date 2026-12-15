import type { ReactNode } from 'react'
import { cn } from '../lib/cn'
import { useInView } from '../lib/motion'

const TICKS = 60

/** A share as a ring of ticks lighting up in turn, with the figure in the middle. The ring itself is decorative. */
export function TickRing({ value, total, children, className, inverse }: { value: number; total: number; children?: ReactNode; className?: string; inverse?: boolean }) {
  const [ref, seen] = useInView<HTMLDivElement>()
  const on = total > 0 ? Math.round(Math.min(1, Math.max(0, value / total)) * TICKS) : 0
  return (
    <div ref={ref} className={cn('relative grid aspect-square place-items-center', className)}>
      <svg aria-hidden="true" viewBox="0 0 120 120" className="absolute inset-0 size-full">
        {Array.from({ length: TICKS }, (_, i) => (
          <line
            key={i}
            x1="60"
            y1="4"
            x2="60"
            y2="16"
            strokeWidth="3"
            strokeLinecap="round"
            transform={`rotate(${(i * 360) / TICKS} 60 60)`}
            className={cn('transition-[stroke] duration-300', seen && i < on ? (inverse ? 'stroke-brand-400' : 'stroke-brand-600') : inverse ? 'stroke-white/15' : 'stroke-navy-900/10')}
            style={{ transitionDelay: `${i * 14}ms` }}
          />
        ))}
      </svg>
      <div className="relative text-center">{children}</div>
    </div>
  )
}
