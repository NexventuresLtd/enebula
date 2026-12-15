import { useCallback, useEffect, useRef, useState, type ComponentPropsWithRef } from 'react'
import { useTranslation } from 'react-i18next'
import { cn } from '../lib/cn'
import { inputClass } from './Field'
import { EyeIcon, EyeOffIcon } from './icons'

export interface SecretInputProps extends Omit<ComponentPropsWithRef<'input'>, 'type'> {
  /** Which secret this is; it only changes the words ("Show password" / "Show PIN"). */
  kind?: 'password' | 'pin'
}

/**
 * A password or PIN field with a show/hide button inside it. Use it inside a
 * `Field` (spread the control props onto it) for every `type="password"` input.
 *
 * - The button is a real `<button type="button">`: it never submits the form,
 *   takes one Tab stop (no trap), is 44 px wide (the field is at least 44 px
 *   tall) and has a visible focus ring.
 * - The accessible name says what the button does next and follows the state
 *   ("Show password" / "Hide password"). One convention only: there is no
 *   `aria-pressed`. The secret itself is never in the button, only in the
 *   input's value.
 * - The input is not spell-checked, capitalised or auto-corrected (so the secret
 *   is not sent to a spell-check service or changed); a PIN asks for the numeric
 *   keyboard. The caller's props win over these defaults.
 * - A `ref` passed in reaches the input (to move focus to it), next to the one
 *   this component keeps for its own form listeners.
 * - Edge's own reveal and clear icons are hidden so they never sit under the eye.
 * - The field is masked again when its form is submitted or reset, and a field
 *   that unmounts takes its state with it, so a secret is never left showing.
 */
export function SecretInput({ kind = 'password', className, ref, ...rest }: SecretInputProps) {
  const { t } = useTranslation()
  const [visible, setVisible] = useState(false)
  const input = useRef<HTMLInputElement | null>(null)
  const setRef = useCallback(
    (el: HTMLInputElement | null) => {
      input.current = el
      if (typeof ref === 'function') ref(el)
      else if (ref) ref.current = el
    },
    [ref],
  )

  useEffect(() => {
    const form = input.current?.form
    if (!form) return
    const mask = () => setVisible(false)
    // Capture phase: masked even if the form's own submit handler stops the event.
    form.addEventListener('submit', mask, true)
    form.addEventListener('reset', mask)
    return () => {
      form.removeEventListener('submit', mask, true)
      form.removeEventListener('reset', mask)
    }
  }, [])

  const Icon = visible ? EyeOffIcon : EyeIcon
  return (
    <div className="relative">
      <input
        ref={setRef}
        type={visible ? 'text' : 'password'}
        spellCheck={false}
        autoCapitalize="off"
        autoCorrect="off"
        inputMode={kind === 'pin' ? 'numeric' : undefined}
        className={cn(inputClass, 'pr-12 [&::-ms-clear]:hidden [&::-ms-reveal]:hidden', className)}
        {...rest}
      />
      <button
        type="button"
        aria-label={t(visible ? (kind === 'pin' ? 'auth.hidePin' : 'auth.hidePassword') : kind === 'pin' ? 'auth.showPin' : 'auth.showPassword')}
        onClick={() => setVisible((v) => !v)}
        className="absolute inset-y-0 right-0 inline-flex w-11 items-center justify-center rounded-r-lg text-slate-600 hover:text-slate-900 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-brand-700"
      >
        <Icon className="size-5" />
      </button>
    </div>
  )
}
