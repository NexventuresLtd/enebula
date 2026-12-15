export const REASON_MIN = 3
export const REASON_MAX = 200
export const textareaClass =
  'block min-h-11 w-full rounded-lg border border-slate-500 bg-white px-3 py-2.5 text-base text-slate-900 focus:border-brand-600 focus:outline-none focus:ring-2 focus:ring-brand-600/30'

export function reasonValid(reason: string): boolean {
  const n = reason.trim().length
  return n >= REASON_MIN && n <= REASON_MAX
}
