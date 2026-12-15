import type { CSSProperties, HTMLAttributes, ReactNode } from 'react'
import { cn } from '../lib/cn'
import { useInView } from '../lib/motion'

/** Brings its content in when the reader scrolls to it, once. `delay` (ms) puts neighbours one after another. */
export function Reveal({ as: Tag = 'div', delay = 0, className, style, children, ...rest }: Omit<HTMLAttributes<HTMLElement>, 'children'> & { as?: 'div' | 'section' | 'li' | 'article'; delay?: number; children: ReactNode }) {
  const [ref, seen] = useInView<HTMLElement>()
  return (
    <Tag ref={ref as never} data-hidden={seen ? undefined : ''} className={cn('reveal', className)} style={{ ...style, '--reveal-delay': `${delay}ms` } as CSSProperties} {...rest}>
      {children}
    </Tag>
  )
}
