import type { ComponentPropsWithRef, ReactNode } from 'react'
import { Link } from 'react-router'
import { cn } from '../lib/cn'
import { Spinner } from './Spinner'

export type ButtonVariant = 'primary' | 'secondary' | 'danger' | 'ghost' | 'outline'

const VARIANTS: Record<ButtonVariant, string> = {
  primary: 'bg-linear-to-b from-brand-700 to-brand-800 text-white shadow-brand hover:from-brand-800 hover:to-brand-900',
  secondary: 'bg-brand-50 text-brand-800 ring-1 ring-inset ring-brand-600/15 hover:bg-brand-100',
  danger: 'bg-danger-600 text-white hover:bg-danger-700',
  ghost: 'bg-transparent text-brand-800 underline underline-offset-4 hover:text-brand-900',
  outline: 'border border-slate-300 bg-white/80 text-slate-800 shadow-xs hover:border-slate-400 hover:bg-white',
}

/** Focus ring shared by every interactive element. */
export const focusRing = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-700 focus-visible:ring-offset-2'

export interface ButtonProps extends ComponentPropsWithRef<'button'> {
  variant?: ButtonVariant
  size?: 'sm' | 'md'
  block?: boolean
  /** Shows a spinner and disables the button; pass the progressive label as children. */
  busy?: boolean
  children: ReactNode
}

function buttonClass({ variant = 'primary', size = 'md', block, className }: { variant?: ButtonVariant; size?: 'sm' | 'md'; block?: boolean; className?: string } = {}) {
  return cn(
    'inline-flex items-center justify-center gap-2 rounded-full font-semibold transition duration-150 ease-out-soft active:scale-[0.98] [&>svg]:size-4 [&>svg]:shrink-0',
    'disabled:cursor-default disabled:opacity-50 disabled:shadow-none disabled:active:scale-100',
    size === 'md' ? 'min-h-11 px-5.5 py-3 text-[0.9375rem]' : 'min-h-11 px-4 py-1.5 text-sm md:min-h-9',
    block && 'w-full',
    VARIANTS[variant],
    focusRing,
    className,
  )
}

export function Button({ variant = 'primary', size = 'md', block, busy, disabled, className, type = 'button', children, ...rest }: ButtonProps) {
  return (
    <button type={type} disabled={disabled || busy} aria-busy={busy || undefined} className={buttonClass({ variant, size, block, className })} {...rest}>
      {busy && <Spinner className="size-4" />}
      {children}
    </button>
  )
}

interface ButtonLinkBase {
  variant?: ButtonVariant
  size?: 'sm' | 'md'
  block?: boolean
  className?: string
  children: ReactNode
  'aria-label'?: string
}

/**
 * A link that looks like a Button: an in-app route (`to`), or a page outside
 * the app (`href`, opened in a new tab with rel="noopener noreferrer").
 */
export function ButtonLink(props: ButtonLinkBase & ({ to: string; href?: never } | { href: string; to?: never })) {
  const { variant, size, block, className, children } = props
  const cls = buttonClass({ variant, size, block, className })
  const label = props['aria-label'] ? { 'aria-label': props['aria-label'] } : {}
  if (props.to !== undefined) {
    return (
      <Link to={props.to} className={cls} {...label}>
        {children}
      </Link>
    )
  }
  return (
    <a href={props.href} className={cls} target="_blank" rel="noopener noreferrer" {...label}>
      {children}
    </a>
  )
}
