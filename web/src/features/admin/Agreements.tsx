import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Badge } from '../../components/Badge'
import { Plus } from 'lucide-react'
import { Button } from '../../components/Button'
import { ConfirmDialog } from '../../components/ConfirmDialog'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { FormError } from '../../components/FormError'
import { PageHeader } from '../../components/PageHeader'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { formatBpsPercent, formatDateTime, formatRwf } from '../../lib/format'
import { SelectField, TextField } from './fields'
import { adminError, useTranslation } from './i18n'
import { parseScaled } from './numbers'
import { kigaliIso, periodStates, periodValid } from './period'
import type { Agreement, Station } from './types'
import { BackLink, DataTable, TableSkeleton } from './ui'
import { getAll } from './usePaged'

const MODELS = ['revenue_share', 'host_fee', 'hybrid'] as const

function NewAgreement({ orgId, stations, onClose }: { orgId: string; stations: Station[]; onClose: () => void }) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const toast = useToast()
  const [f, setF] = useState({ model: 'revenue_share', share: '', fee: '', buy: '', vat: '18', station: '', from: '', to: '' })
  const set = (k: keyof typeof f) => (v: string) => setF({ ...f, [k]: v })
  const hasShare = f.model !== 'host_fee'
  const hasFee = f.model !== 'revenue_share'
  const share = hasShare ? parseScaled(f.share, 2) : 0
  const fee = hasFee ? parseScaled(f.fee, 0) : 0
  const buy = parseScaled(f.buy, 0)
  const vat = parseScaled(f.vat, 2)
  const pctOk = (n: number | null) => n !== null && n <= 10_000
  const periodOk = periodValid(f.from, f.to)
  const add = useMutation({
    mutationFn: () =>
      api.post(`/admin/organizations/${encodeURIComponent(orgId)}/agreements`, {
        model: f.model,
        revenue_share_bps: share,
        energy_buy_price_rwf_kwh: buy,
        host_fee_per_session_rwf: fee,
        vat_bps: vat,
        ...(f.station ? { station_id: f.station } : {}),
        ...(f.from ? { valid_from: kigaliIso(f.from) } : {}),
        ...(f.to ? { valid_to: kigaliIso(f.to) } : {}),
      }),
    onSuccess: () => {
      toast.show({ message: t('admin.station.saved'), tone: 'success' })
      onClose()
      void qc.invalidateQueries({ queryKey: ['admin', 'agreements', orgId] })
    },
  })
  return (
    <ConfirmDialog
      open
      title={t('admin.agreement.add')}
      description={t('admin.agreement.addDesc')}
      confirmLabel={t('admin.agreement.add')}
      busy={add.isPending}
      confirmDisabled={!pctOk(share) || !pctOk(vat) || fee === null || buy === null || !periodOk}
      onCancel={onClose}
      onConfirm={() => add.mutate()}
    >
      <SelectField label={t('admin.agreement.model')} value={f.model} onChange={set('model')}>
        {MODELS.map((m) => (
          <option key={m} value={m}>
            {t(`admin.agreement.models.${m}`)}
          </option>
        ))}
      </SelectField>
      {hasShare && <TextField label={t('admin.agreement.share')} inputMode="decimal" value={f.share} error={f.share !== '' && !pctOk(share) && t('admin.tariff.percentInvalid')} onChange={set('share')} />}
      {hasFee && <TextField label={t('admin.agreement.fee')} inputMode="numeric" value={f.fee} error={f.fee !== '' && fee === null && t('admin.tariff.wholeInvalid')} onChange={set('fee')} />}
      <TextField label={t('admin.agreement.buy')} inputMode="numeric" value={f.buy} error={f.buy !== '' && buy === null && t('admin.tariff.wholeInvalid')} onChange={set('buy')} />
      <TextField label={t('admin.agreement.vat')} inputMode="decimal" value={f.vat} error={!pctOk(vat) && t('admin.tariff.percentInvalid')} onChange={set('vat')} />
      <SelectField label={t('admin.agreement.station')} value={f.station} onChange={set('station')}>
        <option value="">{t('admin.agreement.allStations')}</option>
        {stations.map((s) => (
          <option key={s.id} value={s.id}>
            {s.name}
          </option>
        ))}
      </SelectField>
      <TextField label={t('admin.tariff.from')} optional type="datetime-local" hint={t('admin.tariff.fromHint')} value={f.from} onChange={set('from')} />
      <TextField label={t('admin.tariff.to')} optional type="datetime-local" hint={t('admin.tariff.toHint')} error={!periodOk && t('admin.tariff.toInvalid')} value={f.to} onChange={set('to')} />
      <FormError>{add.error ? adminError(t, add.error) : undefined}</FormError>
    </ConfirmDialog>
  )
}

/** A partner's agreements (`/admin/organizations?org=&view=agreements`): what it is owed, now and over time. */
export function Agreements({ orgId }: { orgId: string }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const [adding, setAdding] = useState(false)
  const list = useQuery({
    queryKey: ['admin', 'agreements', orgId],
    queryFn: async ({ signal }) => ({ rows: (await api.get<Agreement[] | null>(`/admin/organizations/${encodeURIComponent(orgId)}/agreements`, { signal })) ?? [], at: Date.now() }),
  })
  const stations = useQuery({ queryKey: ['admin', 'org-stations', orgId], queryFn: ({ signal }) => getAll<Station>('/admin/stations', { organization_id: orgId }, signal) })
  const names = new Map((stations.data ?? []).map((s) => [s.id, s.name]))

  let body
  if (list.isPending) body = <TableSkeleton />
  else if (list.isError) body = <ErrorState title={t('admin.loadFailed')} message={adminError(t, list.error)} onRetry={() => void list.refetch()} />
  else if (list.data.rows.length === 0) body = <EmptyState title={t('admin.agreement.empty')} />
  else {
    const { rows, at } = list.data
    // A station's own agreement and the general one are separate series.
    const states = new Map([...new Set(rows.map((r) => r.station_id))].flatMap((st) => [...periodStates(rows.filter((r) => r.station_id === st), at)]))
    body = (
      <DataTable
        label={t('admin.agreement.title')}
        rows={rows}
        rowKey={(r) => r.id}
        columns={[
          { key: 'st', header: t('admin.col.status'), cell: (r) => <PeriodBadge state={states.get(r.id) ?? 'ended'} /> },
          { key: 'm', header: t('admin.agreement.model'), cell: (r) => t(`admin.agreement.models.${r.model}`, { defaultValue: r.model }) },
          { key: 's', header: t('admin.agreement.station'), cell: (r) => (r.station_id ? (names.get(r.station_id) ?? r.station_id) : t('admin.agreement.allStations')) },
          {
            key: 't',
            header: t('admin.agreement.terms'),
            cell: (r) => (
              <ul className="text-xs">
                <li>{`${t('admin.agreement.share')}: ${formatBpsPercent(r.revenue_share_bps, lng)}`}</li>
                <li>{`${t('admin.agreement.fee')}: ${formatRwf(r.host_fee_per_session_rwf, lng)}`}</li>
                <li>{`${t('admin.agreement.buy')}: ${formatRwf(r.energy_buy_price_rwf_kwh, lng)}`}</li>
                <li>{`${t('admin.agreement.vat')}: ${formatBpsPercent(r.vat_bps, lng)}`}</li>
              </ul>
            ),
          },
          { key: 'p', header: t('admin.agreement.period'), cell: (r) => <span className="tabular text-xs">{`${formatDateTime(r.valid_from, lng)} – ${formatDateTime(r.valid_to, lng) || t('admin.agreement.noEnd')}`}</span> },
        ]}
      />
    )
  }
  return (
    <>
      <BackLink to="/admin/organizations">{t('nav.organizations')}</BackLink>
      <PageHeader title={t('admin.agreement.title')} subtitle={t('admin.agreement.intro')} actions={<Button onClick={() => setAdding(true)}><Plus aria-hidden="true" />{t('admin.agreement.add')}</Button>} />
      {body}
      {adding && <NewAgreement orgId={orgId} stations={stations.data ?? []} onClose={() => setAdding(false)} />}
    </>
  )
}

export function PeriodBadge({ state }: { state: 'current' | 'scheduled' | 'ended' | 'replaced' }) {
  const { t } = useTranslation()
  return <Badge tone={state === 'current' ? 'success' : state === 'scheduled' ? 'info' : 'neutral'}>{t(`admin.tariff.state.${state}`)}</Badge>
}
