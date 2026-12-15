/** Keeps only the digits of what was typed or pasted, at most `max` of them. */
export function digitsOnly(value: string, max: number): string {
  return value.replace(/\D/g, '').slice(0, max)
}

/** A wallet PIN is exactly four digits. */
export const PIN_LENGTH = 4
export const isPin = (value: string) => new RegExp(`^\\d{${PIN_LENGTH}}$`).test(value)
