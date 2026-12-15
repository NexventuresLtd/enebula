import type { CSSProperties } from 'react'
import { useInView } from '../lib/motion'

export interface Ring {
  value: number
  total: number
  /** Any CSS colour. */
  color: string
}

/** Up to four shares as rings inside one another. Decorative: always beside the same figures as text. */
export function RingStack({ rings, size = 200, stroke = 14, gap = 8, track = 'rgb(255 255 255 / 0.1)', className }: { rings: Ring[]; size?: number; stroke?: number; gap?: number; track?: string; className?: string }) {
  const [ref, seen] = useInView<SVGSVGElement>()
  return (
    <svg ref={ref} aria-hidden="true" viewBox={`0 0 ${size} ${size}`} className={className}>
      <g transform={`rotate(-90 ${size / 2} ${size / 2})`} fill="none" strokeWidth={stroke} strokeLinecap="round">
        {rings.map((ring, i) => {
          const r = size / 2 - stroke / 2 - i * (stroke + gap)
          const length = 2 * Math.PI * r
          const share = ring.total > 0 ? Math.min(1, Math.max(0, ring.value / ring.total)) : 0
          return (
            <g key={i}>
              <circle cx={size / 2} cy={size / 2} r={r} stroke={track} />
              {seen && share > 0 && (
                <circle
                  cx={size / 2}
                  cy={size / 2}
                  r={r}
                  stroke={ring.color}
                  strokeDasharray={length}
                  strokeDashoffset={length * (1 - share)}
                  className="animate-gauge transition-[stroke-dashoffset] duration-700"
                  style={{ '--gauge-length': length, animationDelay: `${i * 140}ms` } as CSSProperties}
                />
              )}
            </g>
          )
        })}
      </g>
    </svg>
  )
}
