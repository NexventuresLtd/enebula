import { useEffect, useState } from 'react'
import { cn } from '../../lib/cn'
import { useReducedMotion } from '../../lib/useReducedMotion'

/** Photographs from enebularw.com, served by this app. */
const SLIDES = ['/hero/station-dusk.webp', '/hero/fast-charger.webp', '/hero/plug-in.webp']
const EVERY_MS = 5500

/** The sliding photographs behind the sign-in panel, washed into its navy. Decoration only. */
export function HeroSlides() {
  const still = useReducedMotion()
  const [at, setAt] = useState(0)
  useEffect(() => {
    if (still) return
    const id = setInterval(() => setAt((n) => (n + 1) % SLIDES.length), EVERY_MS)
    return () => clearInterval(id)
  }, [still])
  return (
    <div aria-hidden="true" className="absolute inset-0 -z-10 overflow-hidden">
      <div className="flex h-full transition-transform duration-1000 ease-out-soft" style={{ transform: `translateX(-${at * 100}%)` }}>
        {SLIDES.map((src, i) => (
          <img key={src} src={src} alt="" className={cn('h-full w-full shrink-0 object-cover transition-transform duration-[6000ms] ease-linear', !still && i === at ? 'scale-110' : 'scale-100')} />
        ))}
      </div>
      {/* The wash keeps the words readable over any photograph. */}
      <div className="absolute inset-0 bg-gradient-to-b from-navy-950/85 via-navy-900/45 to-navy-950/90" />
      <ul className="absolute top-5 right-6 flex gap-1.5">
        {SLIDES.map((src, i) => (
          <li key={src} className={cn('h-1.5 rounded-full transition-all duration-500', i === at ? 'w-7 bg-white' : 'w-1.5 bg-white/45')} />
        ))}
      </ul>
    </div>
  )
}
