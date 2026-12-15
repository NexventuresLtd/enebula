import { useEffect, useRef, useState } from 'react'
import { still, useInView } from '../lib/motion'

const DURATION = 900

/** A figure that counts to its value when it comes on screen and when it changes. Readers of the page only ever get the real value. */
export function CountUp({ value, format = String }: { value: number; format?: (n: number) => string }) {
  const [ref, seen] = useInView<HTMLSpanElement>()
  const [shown, setShown] = useState<number | null>(() => (still() ? null : 0)) // null: the value itself
  const from = useRef(0)
  useEffect(() => {
    if (!seen || still()) return
    const start = from.current
    from.current = value
    if (start === value) {
      setShown(null)
      return
    }
    let frame = 0
    let t0 = 0
    const step = (t: number) => {
      t0 ||= t
      const p = Math.min(1, (t - t0) / DURATION)
      if (p < 1) {
        setShown(Math.round(start + (value - start) * (1 - (1 - p) ** 4)))
        frame = requestAnimationFrame(step)
      } else setShown(null)
    }
    frame = requestAnimationFrame(step)
    return () => cancelAnimationFrame(frame)
  }, [value, seen])
  if (shown === null) return <>{format(value)}</>
  return (
    <span ref={ref}>
      <span aria-hidden="true">{format(shown)}</span>
      <span className="sr-only">{format(value)}</span>
    </span>
  )
}
