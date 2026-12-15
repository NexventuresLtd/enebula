import { CountUp } from '../../components/CountUp'
import { StatTile, type StatTileProps } from '../../components/StatTile'
import { formatRwfParts } from '../../lib/format'

/** An amount as a tile, with a line saying exactly what it counts. */
export function Money({ rwf, lng, ...tile }: Omit<StatTileProps, 'value' | 'unit'> & { rwf: number; lng: string }) {
  return <StatTile {...tile} value={<CountUp value={rwf} format={(n) => formatRwfParts(n, lng).value} />} unit={formatRwfParts(rwf, lng).unit} />
}
