import type { Ref } from 'react'
import { SecretInput } from '../../components/SecretInput'
import { Field } from '../../components/Field'
import { PIN_LENGTH, digitsOnly } from './inputs'

/**
 * A wallet-PIN field: the shared SecretInput (masked, show/hide button, numeric
 * keyboard, no spell-check), digits only, four at most, and no autocomplete, so
 * the browser neither suggests nor remembers it.
 */
export function PinField({
  label,
  hint,
  error,
  value,
  onChange,
  inputRef,
  autoFocus,
  disabled,
}: {
  label: string
  hint?: string
  error?: string
  value: string
  onChange: (value: string) => void
  inputRef?: Ref<HTMLInputElement>
  autoFocus?: boolean
  disabled?: boolean
}) {
  return (
    <Field label={label} hint={hint} error={error}>
      {(control) => (
        <SecretInput
          {...control}
          kind="pin"
          ref={inputRef}
          value={value}
          onChange={(e) => onChange(digitsOnly(e.target.value, PIN_LENGTH))}
          autoComplete="off"
          maxLength={PIN_LENGTH}
          className="tabular tracking-[0.4em]"
          autoFocus={autoFocus}
          disabled={disabled}
        />
      )}
    </Field>
  )
}
