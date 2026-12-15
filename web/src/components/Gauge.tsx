import type { CSSProperties } from 'react'
import { cn } from '../lib/cn'

/**
 * A share of a whole as a ring (3 of 4 chargers online). Decorative: always
 * beside the same figure as text. An empty whole draws the track only.
 */
export function Gauge({ value, total, size = 44, stroke = 5, className }: { value: number; total: number; size?: number; stroke?: number; className?: string }) {
  const r = (size - stroke) / 2
  const length = 2 * Math.PI * r
  const share = total > 0 ? Math.min(1, Math.max(0, value / total)) : 0
  return (
    <svg aria-hidden="true" width={size} height={size} viewBox={`0 0 ${size} ${size}`} className={cn('-rotate-90', className)}>
      <circle cx={size / 2} cy={size / 2} r={r} fill="none" strokeWidth={stroke} className="stroke-navy-100" />
      {share > 0 && (
        <circle
          cx={size / 2}
          cy={size / 2}
          r={r}
          fill="none"
          strokeWidth={stroke}
          strokeLinecap="round"
          strokeDasharray={length}
          strokeDashoffset={length * (1 - share)}
          className="animate-gauge stroke-brand-600 transition-[stroke-dashoffset] duration-500"
          style={{ '--gauge-length': length } as CSSProperties}
        />
      )}
    </svg>
  )
}
