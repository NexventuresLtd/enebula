import { cn } from '../lib/cn'

const PATH = 'M8 96 C 90 96, 80 24, 170 24 S 270 100, 392 60'

/** A cable for the dark brand panel; `flowing` moves energy along it (still under prefers-reduced-motion). Decorative. */
export function Cable({ flowing = true, className }: { flowing?: boolean; className?: string }) {
  return (
    <svg aria-hidden="true" viewBox="0 0 400 120" fill="none" className={className} strokeLinecap="round">
      <path d={PATH} className="stroke-white/15" strokeWidth="10" />
      <path d={PATH} className={cn(flowing ? 'animate-flow stroke-brand-400' : 'stroke-white/25')} strokeWidth="3" strokeDasharray="10 22" />
    </svg>
  )
}
