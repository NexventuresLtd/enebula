import { useId, type ReactNode } from 'react'
import { Field, inputClass, TextInput } from '../../components/Field'

/** Small form controls shared by the setup dialogs. */

export function TextField({ label, value, onChange, hint, error, optional, inputMode, type }: { label: string; value: string; onChange: (v: string) => void; hint?: string; error?: string | false; optional?: boolean; inputMode?: 'numeric' | 'decimal'; type?: string }) {
  return (
    <Field label={label} hint={hint} error={error || undefined} optional={optional}>
      {(c) => <TextInput {...c} type={type} inputMode={inputMode} autoComplete="off" value={value} onChange={(e) => onChange(e.target.value)} />}
    </Field>
  )
}

export function SelectField({ label, value, onChange, hint, children }: { label: string; value: string; onChange: (v: string) => void; hint?: string; children: ReactNode }) {
  return (
    <Field label={label} hint={hint}>
      {(c) => (
        <select {...c} className={inputClass} value={value} onChange={(e) => onChange(e.target.value)}>
          {children}
        </select>
      )}
    </Field>
  )
}

export function CheckField({ label, checked, onChange, hint }: { label: string; checked: boolean; onChange: (v: boolean) => void; hint?: string }) {
  const id = useId()
  return (
    <div className="mb-4">
      <label className="flex min-h-11 items-center gap-3 text-sm font-semibold text-slate-800">
        <input type="checkbox" className="size-5 accent-brand-700" checked={checked} aria-describedby={hint ? id : undefined} onChange={(e) => onChange(e.target.checked)} />
        {label}
      </label>
      {hint && (
        <p id={id} className="text-xs text-slate-600">
          {hint}
        </p>
      )}
    </div>
  )
}
