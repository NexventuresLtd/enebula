import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { Button } from '../../components/Button'
import { Field, inputClass } from '../../components/Field'
import { PageHeader } from '../../components/PageHeader'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { saveBlob } from '../../lib/download'
import { formatDateTime, formatKwh, formatRwf } from '../../lib/format'
import { adminError, useTranslation } from './i18n'
import { SessionDetail } from './SessionDetail'
import { SessionState } from './SessionState'
import type { AdminSession } from './types'
import { usePaged, withQuery } from './usePaged'
import { DataTable, PagedView, SimulatedTag } from './ui'

const STATES = ['active', 'reconciliation_pending', 'authorized', 'start_requested', 'starting', 'charging', 'stop_requested', 'stopping', 'interrupted', 'completed', 'failed', 'payment_pending', 'created'] as const

/** /admin/sessions: every session, newest first, filter by state, CSV download; `?id=` opens one. Phones are masked by the API. */
export default function Sessions() {
  const [params] = useSearchParams()
  const id = params.get('id')
  return id ? <SessionDetail key={id} id={id} /> : <SessionList />
}

function SessionList() {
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
              { key: 'when', header: t('admin.col.started'), cell: (r) => (
                  <Link className="tabular text-xs font-semibold text-brand-700 underline underline-offset-2" to={`/admin/sessions?id=${encodeURIComponent(r.id)}`}>
                    {formatDateTime(r.started_at ?? r.created_at, lng)}
                  </Link>
                ) },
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
