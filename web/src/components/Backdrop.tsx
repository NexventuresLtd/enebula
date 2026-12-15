/**
 * The ground behind a page: mint, with a charging cable that fills with green as
 * the page is scrolled (`--scroll`, see useScroll). Its parent must be `isolate`.
 */
export function Backdrop() {
  const cable = 'M-40 640 C 200 540, 300 850, 560 760 S 860 300, 1060 330 S 1240 120, 1480 90'
  return (
    <div aria-hidden="true" className="app-backdrop pointer-events-none fixed inset-0 -z-10 overflow-hidden print:hidden">
      <svg viewBox="0 0 1440 900" preserveAspectRatio="xMidYMid slice" className="size-full" fill="none" strokeLinecap="round" style={{ transform: 'translateY(calc(var(--scroll, 0) * -40px)) scale(1.06)' }}>
        <path d="M-60 830 C 220 700, 420 1000, 760 860 S 1180 560, 1500 700" className="stroke-white/50" strokeWidth="5" />
        <path d={cable} className="stroke-navy-900/12" strokeWidth="7" />
        <path d={cable} className="stroke-brand-600/45" strokeWidth="7" pathLength={1} strokeDasharray="1" style={{ strokeDashoffset: 'calc(0.88 - var(--scroll, 0) * 0.88)' }} />
      </svg>
    </div>
  )
}
