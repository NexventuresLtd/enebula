import { useId, type ComponentPropsWithRef, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { cn } from '../lib/cn'

export interface ControlProps {
  id: string
  'aria-invalid'?: true
  'aria-describedby'?: string
}

export interface FieldProps {
  label: ReactNode
  hint?: ReactNode
  error?: ReactNode
  optional?: boolean
  /** Receives the id and aria wiring for the control. */
  children: (control: ControlProps) => ReactNode
  className?: string
}

/** Label + control + hint + error, wired for screen readers. */
export function Field({ label, hint, error, optional, children, className }: FieldProps) {
  const { t } = useTranslation()
  const id = useId()
  const hintId = hint ? `${id}-hint` : undefined
  const errorId = error ? `${id}-error` : undefined
  const describedBy = [hintId, errorId].filter(Boolean).join(' ') || undefined
  return (
    <div className={cn('mb-4', className)}>
      <label htmlFor={id} className="mb-1 block text-sm font-semibold text-slate-800">
        {label} {optional && <span className="font-normal text-slate-600">{t('common.optional')}</span>}
      </label>
      {children({ id, 'aria-invalid': error ? true : undefined, 'aria-describedby': describedBy })}
      {hint && (
        <p id={hintId} className="mt-1 text-xs text-slate-600">
          {hint}
        </p>
      )}
      {error && (
        <p id={errorId} className="mt-1 text-sm text-danger-700">
          {error}
        </p>
      )}
    </div>
  )
}

export const inputClass =
  'block min-h-11 w-full rounded-xl border border-slate-500 bg-white/90 px-3.5 py-2.5 text-base text-slate-900 transition-[border-color,box-shadow] placeholder:text-slate-500 hover:border-slate-600 ' +
  'focus:border-brand-600 focus:outline-none focus:bg-white focus:ring-4 focus:ring-brand-600/20 aria-[invalid=true]:border-danger-600 disabled:bg-slate-50'

export function TextInput({ className, ...rest }: ComponentPropsWithRef<'input'>) {
  return <input className={cn(inputClass, className)} {...rest} />
}
