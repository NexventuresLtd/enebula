import type { CSSProperties, ReactNode } from 'react'
import { cn } from '../lib/cn'
import { useInView } from '../lib/motion'

const R = 50
const LENGTH = 2 * Math.PI * R

/** What a total is made of, as arcs of one ring drawn when it comes on screen. Decorative: the parts are listed beside it. */
export function Donut({ parts, children, className }: { parts: { value: number; color: string }[]; children?: ReactNode; className?: string }) {
  const [ref, seen] = useInView<HTMLDivElement>()
  const shown = parts.filter((p) => p.value > 0)
  const whole = shown.reduce((n, p) => n + p.value, 0)
  const gap = shown.length > 1 ? 4 : 0
  const arcs = shown.map((p, i) => ({ ...p, length: (p.value / whole) * LENGTH, start: (shown.slice(0, i).reduce((n, q) => n + q.value, 0) / whole) * 360 }))
  return (
    <div ref={ref} className={cn('relative grid aspect-square place-items-center', className)}>
      <svg aria-hidden="true" viewBox="0 0 120 120" fill="none" strokeWidth="14" className="absolute inset-0 size-full -rotate-90">
        <circle cx="60" cy="60" r={R} className="stroke-white/10" />
        {seen &&
          arcs.map((a, i) => (
            <circle
              key={i}
              cx="60"
              cy="60"
              r={R}
              stroke={a.color}
              strokeDasharray={`${Math.max(1, a.length - gap)} ${LENGTH}`}
              transform={`rotate(${a.start} 60 60)`}
              className="animate-gauge"
              style={{ '--gauge-length': a.length, animationDelay: `${i * 160}ms` } as CSSProperties}
            />
          ))}
      </svg>
      <div className="relative text-center">{children}</div>
    </div>
  )
}
