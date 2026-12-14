import type { ComponentPropsWithRef, ReactNode } from 'react'
import { cn } from '../lib/cn'
import { Spinner } from './Spinner'

export type ButtonVariant = 'primary' | 'secondary' | 'danger' | 'ghost' | 'outline'

const VARIANTS: Record<ButtonVariant, string> = {
  primary: 'bg-brand-700 text-white hover:bg-brand-800',
  secondary: 'bg-brand-50 text-brand-800 hover:bg-brand-100',
  danger: 'bg-danger-600 text-white hover:bg-danger-700',
  ghost: 'bg-transparent text-brand-700 underline underline-offset-4 hover:text-brand-800',
  outline: 'border border-slate-300 bg-white text-slate-800 hover:bg-slate-50',
}

/** Focus ring shared by every interactive element. */
export const focusRing = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-600 focus-visible:ring-offset-2'

export interface ButtonProps extends ComponentPropsWithRef<'button'> {
  variant?: ButtonVariant
  size?: 'sm' | 'md'
  block?: boolean
  /** Shows a spinner and disables the button; pass the progressive label as children. */
  busy?: boolean
  children: ReactNode
}

export function Button({ variant = 'primary', size = 'md', block, busy, disabled, className, type = 'button', children, ...rest }: ButtonProps) {
  return (
    <button
      type={type}
      disabled={disabled || busy}
      aria-busy={busy || undefined}
      className={cn(
        'inline-flex items-center justify-center gap-2 rounded-lg font-semibold transition-colors',
        'disabled:cursor-default disabled:opacity-50',
        size === 'md' ? 'min-h-11 px-4 py-2.5 text-base' : 'min-h-11 px-3 py-1.5 text-sm md:min-h-9',
        block && 'w-full',
        VARIANTS[variant],
        focusRing,
        className,
      )}
      {...rest}
    >
      {busy && <Spinner className="size-4" />}
      {children}
    </button>
  )
}
