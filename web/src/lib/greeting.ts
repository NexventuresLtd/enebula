/** The part of the day in Rwanda, for a greeting. */
export function partOfDay(now = new Date()): 'morning' | 'afternoon' | 'evening' {
  const hour = Number(new Intl.DateTimeFormat('en-GB', { hour: '2-digit', hourCycle: 'h23', timeZone: 'Africa/Kigali' }).format(now))
  return hour < 12 ? 'morning' : hour < 17 ? 'afternoon' : 'evening'
}
