import type { ReactNode } from 'react'
import { Card } from '../../components/Card'
import { useTranslation } from './i18n'
import { Row, SimulatedTag } from './ui'

/** Test activity, kept apart from the real figures and tagged. Shown only when there is some. */
export function Simulated({ note, rows }: { note: string; rows: { label: string; value: ReactNode; show: boolean }[] }) {
  const { t } = useTranslation()
  const shown = rows.filter((r) => r.show)
  if (shown.length === 0) return null
  const title = t('admin.sim.title')
  return (
    <section aria-label={title} className="mt-6">
      <Card className="border-warning-600">
        <h2 className="font-semibold text-navy-900">
          {title}
          <SimulatedTag />
        </h2>
        <p className="mt-1 text-xs text-slate-600">{note}</p>
        <dl className="mt-2">
          {shown.map((r) => (
            <Row key={r.label} label={r.label}>
              {r.value}
            </Row>
          ))}
        </dl>
      </Card>
    </section>
  )
}
