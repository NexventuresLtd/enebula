import { Link } from 'react-router'
import { ArrowUpRight } from 'lucide-react'
import { cn } from '../lib/cn'
import { focusRing } from './Button'

/** The round arrow in a tile's corner. `label` says where it goes; `plain` on a white card. */
export function ArrowLink({ to, label, plain, className }: { to: string; label: string; plain?: boolean; className?: string }) {
  return (
    <Link to={to} aria-label={label} title={label} className={cn('group/arrow inline-flex size-11 shrink-0 items-center justify-center rounded-full text-navy-900 transition duration-200 ease-out-soft hover:scale-108 hover:bg-navy-900 hover:text-white', plain ? 'bg-canvas' : 'bg-white shadow-xs', focusRing, className)}>
      <ArrowUpRight aria-hidden="true" className="size-5 transition-transform duration-200 group-hover/arrow:translate-x-0.5 group-hover/arrow:-translate-y-0.5" />
    </Link>
  )
}
