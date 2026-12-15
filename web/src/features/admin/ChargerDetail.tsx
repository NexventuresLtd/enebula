import { useState } from 'react'
import { useParams } from 'react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useAuth } from '../../app/auth.store'
import { useToast } from '../../components/toast-context'
import { Button } from '../../components/Button'
import { Card, SectionHeader } from '../../components/Card'
import { ErrorState } from '../../components/ErrorState'
import { PageHeader } from '../../components/PageHeader'
import { LoadingBlock } from '../../components/Skeleton'
import { api } from '../../lib/api'
import { formatDateTime } from '../../lib/format'
import { OnlinePill, StatusPill } from './ChargerStatus'
import { adminError, useTranslation } from './i18n'
import type { AdminSession, FleetCharger } from './types'
import { usePaged, useStationEvents } from './usePaged'
import { BackLink, ReasonDialog, Row, SimulatedTag } from './ui'

type Action = { kind: 'stop'; session?: AdminSession } | { kind: 'reset'; hard: boolean } | { kind: 'availability'; connectorNo: number; available: boolean }

/** /admin/chargers/:id: health, connectors, live sessions and the staff commands (each confirmed with a reason). */
export default function ChargerDetail() {
  const { id = '' } = useParams()
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const qc = useQueryClient()
  const toast = useToast()
  const canControl = useAuth((s) => s.user?.permissions.includes('chargers:control') ?? false)
  const key = ['admin', 'fleet', id] as const
  const q = useQuery({ queryKey: key, refetchInterval: 15_000, queryFn: ({ signal }) => api.get<FleetCharger>(`/admin/fleet/${encodeURIComponent(id)}`, { signal }) })
  useStationEvents(q.data?.station_id, key)
  const active = usePaged<AdminSession>('charger-sessions', '/admin/sessions', { state: 'active' }, 10_000)
  const mine = active.rows.filter((s) => s.charger_id === id)
  const [action, setAction] = useState<Action | null>(null)
  const [note, setNote] = useState<string | null>(null)

  const run = useMutation({
    mutationFn: async ({ a, reason }: { a: Action; reason: string }) => {
      const base = `/admin/chargers/${encodeURIComponent(id)}`
      if (a.kind === 'stop') return api.post<{ state: string }>(`${base}/remote-stop`, { reason, ...(a.session ? { session_id: a.session.id } : {}) })
      if (a.kind === 'reset') return api.post<{ status: string }>(`${base}/reset`, { reason, hard: a.hard })
      return api.post<{ status: string }>(`${base}/change-availability`, { reason, connector_no: a.connectorNo, available: a.available })
    },
    onSuccess: (res) => {
      const unknown = (res as { status?: string }).status === 'outcome_unknown'
      setNote(unknown ? t('admin.charger.outcomeUnknown') : null)
      toast.show({ message: unknown ? t('admin.charger.outcomeUnknown') : t('admin.charger.sent'), tone: unknown ? 'info' : 'success' })
      setAction(null)
      void qc.invalidateQueries({ queryKey: ['admin'] })
    },
  })

  if (q.isPending) return <LoadingBlock lines={5} />
  if (q.isError) return <ErrorState title={t('admin.loadFailed')} message={adminError(t, q.error)} onRetry={() => void q.refetch()} />
  const c = q.data

  const title =
    action?.kind === 'stop' ? t('admin.charger.stopTitle') : action?.kind === 'reset' ? t('admin.charger.resetTitle') : action?.kind === 'availability' ? (action.available ? t('admin.charger.enableTitle') : t('admin.charger.disableTitle')) : ''

  return (
    <>
      <BackLink to="/admin/chargers">{t('nav.chargers')}</BackLink>
      <PageHeader
        title={
          <>
            {c.identity}
            {c.is_simulated && <SimulatedTag />}
          </>
        }
        subtitle={`${c.name} · ${c.station_name}`}
        actions={canControl ? (
          <>
            <Button variant="outline" onClick={() => setAction({ kind: 'reset', hard: false })}>
              {t('admin.charger.reset')}
            </Button>
            <Button variant="outline" onClick={() => setAction({ kind: 'reset', hard: true })}>
              {t('admin.charger.hardReset')}
            </Button>
          </>
        ) : undefined}
      />
      {note && (
        <p role="status" className="mb-4 rounded-lg bg-warning-50 px-3 py-2 text-sm text-warning-800">
          {note}
        </p>
      )}
      <Card>
        <dl>
          <Row label={t('admin.col.status')}>
            <OnlinePill online={c.online} />
          </Row>
          <Row label={t('admin.charger.protocol')}>{c.protocol}</Row>
          <Row label={t('admin.charger.vendor')}>{[c.vendor, c.model].filter(Boolean).join(' ') || '—'}</Row>
          <Row label={t('admin.charger.firmware')}>{c.firmware_version ?? '—'}</Row>
          <Row label={t('admin.col.lastSeen')}>{formatDateTime(c.last_seen_at, lng) || '—'}</Row>
        </dl>
      </Card>

      <SectionHeader count={c.connectors.length}>{t('admin.charger.connectors')}</SectionHeader>
      <ul className="space-y-2">
        {c.connectors.map((k) => (
          <li key={k.id}>
            <Card className="flex flex-wrap items-center gap-3 p-4">
              <span className="font-semibold text-navy-900">{t('admin.charger.connectorNo', { number: k.connector_no })}</span>
              <span className="text-sm text-slate-600">{k.type}</span>
              <StatusPill status={k.effective_status ?? 'unavailable'} />
              {canControl && (
                <Button className="ml-auto" size="sm" variant="outline" onClick={() => setAction({ kind: 'availability', connectorNo: k.connector_no, available: !k.enabled })}>
                  {k.enabled ? t('admin.charger.disable') : t('admin.charger.enable')}
                </Button>
              )}
            </Card>
          </li>
        ))}
      </ul>

      <SectionHeader count={mine.length}>{t('admin.charger.activeSessions')}</SectionHeader>
      {mine.length === 0 ? (
        <p className="text-sm text-slate-500">{t('admin.charger.noActive')}</p>
      ) : (
        <ul className="space-y-2">
          {mine.map((s) => (
            <li key={s.id}>
              <Card className="flex flex-wrap items-center gap-3 p-4">
                <span className="text-sm text-slate-800">
                  {t('admin.charger.connectorNo', { number: s.connector_no })} · {s.customer_phone}
                </span>
                {s.simulated && <SimulatedTag />}
                {canControl && (
                  <Button className="ml-auto" size="sm" variant="danger" onClick={() => setAction({ kind: 'stop', session: s })}>
                    {t('admin.charger.stop')}
                  </Button>
                )}
              </Card>
            </li>
          ))}
        </ul>
      )}

      <ReasonDialog
        open={action !== null}
        title={title}
        description={action?.kind === 'stop' ? t('admin.charger.stopDesc') : action?.kind === 'reset' ? t('admin.charger.resetDesc') : t('admin.charger.availDesc')}
        confirmLabel={t('common.confirm')}
        tone={action?.kind === 'stop' ? 'danger' : 'primary'}
        busy={run.isPending}
        error={run.error}
        onCancel={() => {
          run.reset()
          setAction(null)
        }}
        onConfirm={(reason) => action && run.mutate({ a: action, reason })}
      />
    </>
  )
}
