import { useState } from 'react'
import { useParams } from 'react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useAuth } from '../../app/auth.store'
import { TickRing } from '../../components/TickRing'
import { useToast } from '../../components/toast-context'
import { Badge } from '../../components/Badge'
import { Button } from '../../components/Button'
import { ConfirmDialog } from '../../components/ConfirmDialog'
import { FormError } from '../../components/FormError'
import { Card, SectionHeader } from '../../components/Card'
import { ErrorState } from '../../components/ErrorState'
import { PageHeader } from '../../components/PageHeader'
import { LoadingBlock } from '../../components/Skeleton'
import { api } from '../../lib/api'
import { saveBlob } from '../../lib/download'
import { cn } from '../../lib/cn'
import { formatDateTime } from '../../lib/format'
import { ConnectorDialog, EditChargerDialog } from './ChargerForms'
import { OnlinePill, StatusPill } from './ChargerStatus'
import { adminError, useTranslation } from './i18n'
import { SecretCard } from './SecretCard'
import { SessionActions } from './SessionActions'
import { SessionState } from './SessionState'
import type { AdminSession, Connector, FleetCharger } from './types'
import { getAll, useStationEvents } from './usePaged'
import { BackLink, ReasonDialog, SimulatedTag } from './ui'

type Action = { kind: 'reset'; hard: boolean } | { kind: 'availability'; connectorNo: number; available: boolean }

type Setup = { kind: 'edit' } | { kind: 'connector'; connector?: Connector } | { kind: 'rotate' } | { kind: 'qr'; connector: Connector }

/** /admin/chargers/:id: health, connectors, live sessions and the staff commands (each confirmed with a reason). */
export default function ChargerDetail() {
  const { id = '' } = useParams()
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const qc = useQueryClient()
  const toast = useToast()
  const canControl = useAuth((s) => s.user?.permissions.includes('chargers:control') ?? false)
  const canWrite = useAuth((s) => s.user?.permissions.includes('stations:write') ?? false)
  const key = ['admin', 'fleet', id] as const
  const q = useQuery({ queryKey: key, refetchInterval: 15_000, queryFn: ({ signal }) => api.get<FleetCharger>(`/admin/fleet/${encodeURIComponent(id)}`, { signal }) })
  useStationEvents(q.data?.station_id, key)
  const active = useQuery({ queryKey: ['admin', 'active-sessions'], refetchInterval: 10_000, queryFn: ({ signal }) => getAll<AdminSession>('/admin/sessions', { state: 'active' }, signal) })
  const mine = (active.data ?? []).filter((s) => s.charger_id === id)
  const [action, setAction] = useState<Action | null>(null)
  const [note, setNote] = useState<string | null>(null)

  const run = useMutation({
    mutationFn: async ({ a, reason }: { a: Action; reason: string }) => {
      const base = `/admin/chargers/${encodeURIComponent(id)}`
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

  const [setup, setSetup] = useState<Setup | null>(null)
  const [password, setPassword] = useState<string | null>(null)
  const issue = useMutation({
    gcTime: 0, // the answer can hold a password: do not keep it
    mutationFn: async (s: Extract<Setup, { kind: 'rotate' | 'qr' }>) => {
      if (s.kind === 'rotate') return (await api.post<{ ocpp_password: string }>(`/admin/chargers/${encodeURIComponent(id)}/credentials/rotate`)).ocpp_password
      saveBlob(await api.postBlob(`/admin/connectors/${encodeURIComponent(s.connector.id)}/qr`), `qr-${q.data?.identity ?? 'charger'}-${s.connector.connector_no}.png`)
      return null
    },
    onSuccess: (secret) => {
      if (secret) setPassword(secret)
      else toast.show({ message: t('admin.station.qrDone'), tone: 'success' })
      setSetup(null)
      void qc.invalidateQueries({ queryKey: key })
    },
  })

  if (q.isPending) return <LoadingBlock lines={5} />
  if (q.isError) return <ErrorState title={t('admin.loadFailed')} message={adminError(t, q.error)} onRetry={() => void q.refetch()} />
  const c = q.data
  const free = c.connectors.filter((k) => k.effective_status === 'available').length

  const title =
    action?.kind === 'reset' ? t('admin.charger.resetTitle') : action?.kind === 'availability' ? (action.available ? t('admin.charger.enableTitle') : t('admin.charger.disableTitle')) : ''

  return (
    <>
      <BackLink to="/admin/chargers">{t('nav.chargers')}</BackLink>
      <PageHeader
        title={
          <>
            {c.identity}
            {c.is_simulated && <SimulatedTag />}
            {!c.enabled && <Badge className="ml-1.5">{t('admin.charger.disabledBadge')}</Badge>}
          </>
        }
        subtitle={`${c.name} · ${c.station_name}`}
        actions={canControl || canWrite ? (
          <>
            {canWrite && (
              <>
                <Button variant="outline" onClick={() => setSetup({ kind: 'edit' })}>
                  {t('admin.edit')}
                </Button>
                <Button variant="outline" onClick={() => setSetup({ kind: 'rotate' })}>
                  {t('admin.charger.rotate')}
                </Button>
              </>
            )}
            {canControl && (
              <>
                <Button variant="outline" onClick={() => setAction({ kind: 'reset', hard: false })}>
                  {t('admin.charger.reset')}
                </Button>
                <Button variant="outline" onClick={() => setAction({ kind: 'reset', hard: true })}>
                  {t('admin.charger.hardReset')}
                </Button>
              </>
            )}
          </>
        ) : undefined}
      />
      {password && (
        <SecretCard
          label={t('admin.charger.passwordOnce', { identity: c.identity })}
          secret={password}
          onDone={() => {
            setPassword(null)
            issue.reset() // it holds the same password
          }}
        />
      )}
      {note && (
        <p role="status" className="mb-4 rounded-xl bg-warning-50 px-3 py-2 text-sm text-warning-800">
          {note}
        </p>
      )}
      <div className="grid items-start gap-4 xl:grid-cols-12 xl:gap-5">
        <section className={cn('relative animate-rise overflow-hidden rounded-tile p-6 xl:sticky xl:top-24 xl:col-span-4', c.online ? 'bg-mint' : 'bg-blush')}>
          <div className="flex items-center gap-5">
            <TickRing value={free} total={c.connectors.length} className="w-32 shrink-0">
              <span className="tabular font-display text-2xl font-semibold text-navy-900">
                {free}/{c.connectors.length}
              </span>
            </TickRing>
            <div>
              <OnlinePill online={c.online} />
              <p className="mt-2 text-sm font-medium text-navy-900">{t('admin.dash.connectorsAvailable')}</p>
            </div>
          </div>
          <h2 className="mt-6 mb-1 text-lg font-semibold text-navy-900">{t('admin.charger.about')}</h2>
          <dl className="divide-y divide-navy-900/10">
            {(
              [
                [t('admin.charger.protocol'), c.protocol],
                [t('admin.charger.rated'), c.rated_kw ?? '—'],
                [t('admin.charger.vendor'), [c.vendor, c.model].filter(Boolean).join(' ') || '—'],
                [t('admin.charger.firmware'), c.firmware_version ?? '—'],
                [t('admin.col.lastSeen'), formatDateTime(c.last_seen_at, lng) || '—'],
              ] as const
            ).map(([k, v]) => (
              <div key={k} className="flex items-baseline justify-between gap-4 py-2.5 text-sm">
                <dt className="text-slate-700">{k}</dt>
                <dd className="tabular text-right font-semibold text-navy-900">{v}</dd>
              </div>
            ))}
          </dl>
        </section>
        <div className="min-w-0 xl:col-span-8">
      <SectionHeader count={c.connectors.length}>{t('admin.charger.connectors')}</SectionHeader>
      <ul className="stagger space-y-3">
        {c.connectors.map((k) => (
          <li key={k.id}>
            <Card className="flex flex-wrap items-center gap-3 p-4">
              <span className="font-semibold text-navy-900">{t('admin.charger.connectorNo', { number: k.connector_no })}</span>
              <span className="text-sm text-slate-600">{k.type.replace('_', ' ')}</span>
              <StatusPill status={k.effective_status ?? 'unavailable'} />
              {!k.enabled && <Badge>{t('admin.charger.disabledBadge')}</Badge>}
              <span className="ml-auto flex flex-wrap gap-2">
                {canWrite && (
                  <>
                    <Button size="sm" variant="outline" aria-label={t('admin.charger.editConnector', { number: k.connector_no })} onClick={() => setSetup({ kind: 'connector', connector: k })}>
                      {t('admin.edit')}
                    </Button>
                    <Button size="sm" variant="outline" onClick={() => setSetup({ kind: 'qr', connector: k })}>
                      {t('admin.station.qr')}
                    </Button>
                  </>
                )}
                {/* The command changes what the charger reports, not the connector's own "in use" setting (Edit). */}
                {canControl && (
                  <Button size="sm" variant="outline" onClick={() => setAction({ kind: 'availability', connectorNo: k.connector_no, available: k.ocpp_status === 'Unavailable' })}>
                    {k.ocpp_status === 'Unavailable' ? t('admin.charger.enable') : t('admin.charger.disable')}
                  </Button>
                )}
              </span>
            </Card>
          </li>
        ))}
      </ul>

      {canWrite && (
        <Button className="mt-3" size="sm" variant="outline" onClick={() => setSetup({ kind: 'connector' })}>
          {t('admin.charger.addConnector')}
        </Button>
      )}

      <SectionHeader count={mine.length}>{t('admin.charger.activeSessions')}</SectionHeader>
      {mine.length === 0 ? (
        <p className="text-sm text-slate-600">{t('admin.charger.noActive')}</p>
      ) : (
        <ul className="stagger space-y-3">
          {mine.map((s) => (
            <li key={s.id}>
              <Card className="flex flex-wrap items-center gap-3 p-4">
                <span className="text-sm text-slate-800">
                  {t('admin.charger.connectorNo', { number: s.connector_no })} · {s.customer_phone}
                </span>
                {s.simulated && <SimulatedTag />}
                <SessionState state={s.state} />
                <span className="ml-auto">
                  <SessionActions session={s} size="sm" />
                </span>
              </Card>
            </li>
          ))}
        </ul>
      )}

        </div>
      </div>

      {setup?.kind === 'edit' && <EditChargerDialog charger={c} onClose={() => setSetup(null)} />}
      {setup?.kind === 'connector' && <ConnectorDialog charger={c} connector={setup.connector} onClose={() => setSetup(null)} />}
      {(setup?.kind === 'rotate' || setup?.kind === 'qr') && (
        <ConfirmDialog
          open
          tone="danger"
          title={setup.kind === 'rotate' ? t('admin.charger.rotateTitle') : t('admin.qrConnectorTitle', { number: setup.connector.connector_no })}
          description={setup.kind === 'rotate' ? t('admin.charger.rotateDesc') : t('admin.station.qrDesc')}
          confirmLabel={setup.kind === 'rotate' ? t('common.confirm') : t('admin.station.qrConfirm')}
          busy={issue.isPending}
          onCancel={() => {
            issue.reset()
            setSetup(null)
          }}
          onConfirm={() => issue.mutate(setup)}
        >
          <FormError>{issue.error ? adminError(t, issue.error) : undefined}</FormError>
        </ConfirmDialog>
      )}
      <ReasonDialog
        open={action !== null}
        title={title}
        description={action?.kind === 'reset' ? t('admin.charger.resetDesc') : t('admin.charger.availDesc')}
        confirmLabel={t('common.confirm')}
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
