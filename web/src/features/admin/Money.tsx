import { Card } from '../../components/Card'
import { Kpi } from '../../components/Kpi'
import { formatRwfParts } from '../../lib/format'

/** An amount as a card, with a line saying exactly what it counts. */
export function Money({ label, rwf, hint, lng }: { label: string; rwf: number; hint?: string; lng: string }) {
  const p = formatRwfParts(rwf, lng)
  return (
    <Card>
      <Kpi label={label} value={p.value} unit={p.unit} />
      {hint && <p className="mt-2 text-xs text-slate-500">{hint}</p>}
    </Card>
  )
}
