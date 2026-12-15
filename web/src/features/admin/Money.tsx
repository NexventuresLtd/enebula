import type { ComponentType } from 'react'
import type { TileTone } from '../../components/IconTile'
import { StatTile } from '../../components/StatTile'
import { formatRwfParts } from '../../lib/format'

/** An amount as a card, with a line saying exactly what it counts. */
export function Money({ label, rwf, hint, lng, icon, tone }: { label: string; rwf: number; hint?: string; lng: string; icon?: ComponentType<{ className?: string }>; tone?: TileTone }) {
  const p = formatRwfParts(rwf, lng)
  return <StatTile icon={icon} tone={tone} label={label} value={p.value} unit={p.unit} hint={hint} />
}
