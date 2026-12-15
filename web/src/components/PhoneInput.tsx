import type { ComponentPropsWithRef } from 'react'
import { TextInput } from './Field'

/**
 * Phone number input: tel keyboard, autofill, +250 prefilled. Pair with
 * lib/phone.toInternational before sending.
 */
export function PhoneInput(props: Omit<ComponentPropsWithRef<'input'>, 'type'>) {
  return <TextInput type="tel" inputMode="tel" autoComplete="tel" placeholder="+250 788 123 456" {...props} />
}
