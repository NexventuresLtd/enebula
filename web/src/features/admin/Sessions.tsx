import { useState } from 'react'
import { Badge, type BadgeTone } from '../../components/Badge'
import { Button } from '../../components/Button'
import { Field, inputClass } from '../../components/Field'
import { PageHeader } from '../../components/PageHeader'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { saveBlob } from '../../lib/download'
import { formatDateTime, formatKwh, formatRwf } from '../../lib/format'
import { adminError, useTranslation } from './i18n'
import type { AdminSession } from './types'
import { usePaged, withQuery } from './usePaged'
import { DataTable, PagedView, SimulatedTag } from './ui'

const STATES = ['active', 'charging', 'completed', 'failed', 'interrupted', 'reconciliation_pending', 'payment_pending', 'stopping'] as const
const TONE: Record<string, BadgeTone> = { charging: 'brand', completed: 'success', failed: 'danger', interrupted: 'warning', reconciliation_pending: 'warning' }

export function SessionState({ state }: { state: string }) {
  const { t } = useTranslation()
  return <Badge tone={TONE[state] ?? 'neutral'}>{t(`admin.sessionState.${state}`, { defaultValue: state })}</Badge>
}

/** /admin/sessions: every session, newest first, filter by state, CSV download. Phones are masked by the API. */
export default function Sessions() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const toast = useToast()
  const [state, setState] = useState('')
  const [busy, setBusy] = useState(false)
  const paged = usePaged<AdminSession>('sessions', '/admin/sessions', { state: state || undefined }, 15_000)

  async function download() {
    setBusy(true)
    try {
      const blob = await api.blob(withQuery('/admin/sessions', { state: state || undefined, format: 'csv' }))
      saveBlob(blob, 'sessions.csv')
    } catch (e) {
      toast.show({ message: adminError(t, e), tone: 'error' })
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <PageHeader
        title={t('nav.sessions')}
        actions={
          <Button variant="outline" busy={busy} onClick={() => void download()}>
            {t('admin.downloadCsv')}
          </Button>
        }
      />
      <Field label={t('admin.filterState')} className="max-w-sm">
        {(c) => (
          <select {...c} className={inputClass} value={state} onChange={(e) => setState(e.target.value)}>
            <option value="">{t('admin.allStates')}</option>
            {STATES.map((s) => (
              <option key={s} value={s}>
                {t(`admin.sessionState.${s}`)}
              </option>
            ))}
          </select>
        )}
      </Field>
      <PagedView paged={paged} empty={t('admin.sessionsEmpty')}>
        {(rows) => (
          <DataTable
            label={t('nav.sessions')}
            rows={rows}
            rowKey={(r) => r.id}
            columns={[
              { key: 'when', header: t('admin.col.started'), cell: (r) => <span className="tabular text-xs">{formatDateTime(r.started_at ?? r.created_at, lng)}</span> },
              {
                key: 'where',
                header: t('admin.col.charger'),
                cell: (r) => (
                  <>
                    {r.station_name} · {r.charger_identity} #{r.connector_no}
                    {r.simulated && <SimulatedTag />}
                  </>
                ),
              },
              { key: 'who', header: t('admin.col.customer'), cell: (r) => <span className="tabular">{r.customer_phone}</span> },
              { key: 'state', header: t('admin.col.status'), cell: (r) => <SessionState state={r.state} /> },
              { key: 'energy', header: t('admin.col.energy'), className: 'text-right', cell: (r) => <span className="tabular">{formatKwh(r.energy_wh, lng)}</span> },
              { key: 'cost', header: t('admin.col.cost'), className: 'text-right', cell: (r) => <span className="tabular">{formatRwf(r.cost_rwf, lng)}</span> },
            ]}
          />
        )}
      </PagedView>
    </>
  )
}
