import { useId } from 'react'
import { cn } from '../lib/cn'
import { useInView } from '../lib/motion'

const W = 200
const H = 64

/** Smooth path through the points (horizontal control points, so it never overshoots a value). */
function curve(pts: [number, number][]): string {
  return pts.reduce((d, [x, y], i) => {
    if (i === 0) return `M${x} ${y}`
    const [px, py] = pts[i - 1]!
    const mid = (px + x) / 2
    return `${d} C${mid} ${py} ${mid} ${y} ${x} ${y}`
  }, '')
}

/**
 * The shape of the last days behind a figure, drawn when it comes on screen.
 * Decorative: the figure beside it and the trend chart carry the values.
 * Coloured by `currentColor`. Nothing for fewer than two points.
 */
export function Sparkline({ values, className }: { values: number[]; className?: string }) {
  const id = useId()
  const [ref, seen] = useInView<SVGSVGElement>()
  if (values.length < 2) return null
  const max = Math.max(...values, 1)
  const pts = values.map((v, i): [number, number] => [(i / (values.length - 1)) * W, H - 6 - (v / max) * (H - 14)])
  const d = curve(pts)
  return (
    <svg ref={ref} aria-hidden="true" viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" className={cn('block overflow-visible', className)}>
      <defs>
        <linearGradient id={id} x1="0" x2="0" y1="0" y2="1">
          <stop offset="0" stopColor="currentColor" stopOpacity="0.28" />
          <stop offset="1" stopColor="currentColor" stopOpacity="0" />
        </linearGradient>
      </defs>
      {seen && (
        <>
          <path d={`${d} L${W} ${H} L0 ${H} Z`} fill={`url(#${id})`} className="animate-fade" />
          <path d={d} fill="none" stroke="currentColor" strokeWidth="2.5" strokeLinecap="round" vectorEffect="non-scaling-stroke" className="animate-draw" />
        </>
      )}
    </svg>
  )
}
