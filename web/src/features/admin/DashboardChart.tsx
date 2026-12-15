import { Bar, BarChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { useTranslation } from './i18n'
import type { Dashboard } from './types'

/** Network health as bars: chargers online/offline, connectors available/other. Kept in the lazy dashboard chunk. */
export default function DashboardChart({ data }: { data: Dashboard }) {
  const { t } = useTranslation()
  const rows = [
    { name: t('admin.chart.chargers'), good: data.chargers.online, other: data.chargers.offline },
    { name: t('admin.chart.connectors'), good: data.connectors.available, other: Math.max(0, data.connectors.total - data.connectors.available) },
  ]
  const summary = t('admin.chart.summary', {
    online: data.chargers.online,
    offline: data.chargers.offline,
    available: data.connectors.available,
    total: data.connectors.total,
  })
  return (
    <figure aria-label={t('admin.chart.title')} className="m-0">
      <div className="h-48 w-full">
        <ResponsiveContainer width="100%" height="100%" minWidth={0}>
          <BarChart data={rows} layout="vertical" margin={{ left: 8, right: 16 }}>
            <CartesianGrid horizontal={false} stroke="#e2e8f0" />
            <XAxis type="number" allowDecimals={false} />
            <YAxis type="category" dataKey="name" width={96} />
            <Tooltip />
            <Bar dataKey="good" name={t('admin.chart.good')} stackId="a" fill="#00a735" isAnimationActive={false} />
            <Bar dataKey="other" name={t('admin.chart.other')} stackId="a" fill="#64748b" isAnimationActive={false} />
          </BarChart>
        </ResponsiveContainer>
      </div>
      <figcaption className="mt-2 text-sm text-slate-600">{summary}</figcaption>
    </figure>
  )
}
