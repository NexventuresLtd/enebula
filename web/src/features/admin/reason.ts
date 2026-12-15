import { inputClass } from '../../components/Field'

export const REASON_MIN = 3
export const REASON_MAX = 200
export const textareaClass = inputClass

export function reasonValid(reason: string): boolean {
  const n = reason.trim().length
  return n >= REASON_MIN && n <= REASON_MAX
}
