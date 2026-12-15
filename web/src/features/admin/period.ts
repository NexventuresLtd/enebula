/** A datetime-local value, read as Kigali time (UTC+2 all year), as RFC 3339. Undefined when empty. */
export function kigaliIso(local: string): string | undefined {
  return local ? `${local.length === 16 ? `${local}:00` : local}+02:00` : undefined
}

/** Whether an optional end comes after an optional start (an empty start is now). */
export function periodValid(from: string, to: string, now = Date.now()): boolean {
  const end = kigaliIso(to)
  if (!end) return true
  const start = kigaliIso(from)
  return Date.parse(end) > (start ? Date.parse(start) : now)
}

export type PeriodState = 'current' | 'scheduled' | 'ended' | 'replaced'

/**
 * The state of each period of one series, as the server picks them: among those
 * that have started and not ended, the latest start is in force.
 */
export function periodStates(rows: { id: string; valid_from: string; valid_to: string | null }[], now: number): Map<string, PeriodState> {
  const out = new Map<string, PeriodState>()
  let current: { id: string; from: number } | null = null
  for (const r of rows) {
    const from = Date.parse(r.valid_from)
    if (from > now) out.set(r.id, 'scheduled')
    else if (r.valid_to !== null && Date.parse(r.valid_to) <= now) out.set(r.id, 'ended')
    else {
      out.set(r.id, 'replaced')
      if (!current || from > current.from) current = { id: r.id, from }
    }
  }
  if (current) out.set(current.id, 'current')
  return out
}
