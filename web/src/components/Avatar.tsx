import { User } from 'lucide-react'
import { cn } from '../lib/cn'

const TINTS = ['bg-mint', 'bg-butter', 'bg-lilac', 'bg-sky', 'bg-blush']

/** Initials (a person's outline where there is no name, only a number) on a tint that stays the same for the same `name`. Decorative: the name is written beside it. */
export function Avatar({ name, className }: { name: string; className?: string }) {
  const words = name.replace(/[^\p{L}\p{N}\s]/gu, ' ').trim().split(/\s+/).filter(Boolean)
  const initials = words.slice(0, 2).map((w) => w.charAt(0).toUpperCase()).join('')
  const tint = TINTS[[...name].reduce((n, c) => (n * 31 + c.charCodeAt(0)) % 9973, 7) % TINTS.length]
  return (
    <span aria-hidden="true" className={cn('inline-flex size-10 shrink-0 items-center justify-center rounded-full font-display text-sm font-semibold text-navy-900', tint, className)}>
      {/\p{L}/u.test(initials) ? initials : <User className="size-[45%]" />}
    </span>
  )
}
