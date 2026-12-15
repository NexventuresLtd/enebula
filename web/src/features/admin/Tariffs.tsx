import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Badge } from '../../components/Badge'
import { ArrowUpRight, Building2, MapPinned, Plug, Plus } from 'lucide-react'
import { Button, focusRing } from '../../components/Button'
import { Cable } from '../../components/Cable'
import { Card, SectionHeader } from '../../components/Card'
import { ConfirmDialog } from '../../components/ConfirmDialog'
import { ErrorState } from '../../components/ErrorState'
import { FormError } from '../../components/FormError'
import { Kpi } from '../../components/Kpi'
import { PageHeader } from '../../components/PageHeader'
import { Reveal } from '../../components/Reveal'
import { useToast } from '../../components/toast-context'
import { api, ApiError } from '../../lib/api'
import { cn } from '../../lib/cn'
import { formatBpsPercent, formatDateTime, formatKwh, formatRwf, formatRwfParts } from '../../lib/format'
import { PeriodBadge } from './Agreements'
import { CheckField, SelectField, TextField } from './fields'
import { adminError, useTranslation } from './i18n'
import { parseScaled } from './numbers'
import { kigaliIso, periodStates, periodValid } from './period'
import type { FleetCharger, Organization, Station, Tariff, TariffScope, TariffVersion } from './types'
import { BackLink, DataTable, PagedView, Row, TableSkeleton } from './ui'
import { getAll, usePaged } from './usePaged'

const SCOPES: TariffScope[] = ['organization', 'station', 'connector']

const SCOPE_LOOK = { organization: { icon: Building2, tint: 'bg-lilac' }, station: { icon: MapPinned, tint: 'bg-butter' }, connector: { icon: Plug, tint: 'bg-mint' } } as const

/** Everything a tariff can apply to, by scope, with a name to show. */
function useTargets() {
  return useQuery({
    queryKey: ['admin', 'tariff-targets'],
    queryFn: async ({ signal }): Promise<Record<TariffScope, { id: string; name: string }[]>> => {
      const [orgs, stations, chargers] = await Promise.all([
        getAll<Organization>('/admin/organizations', {}, signal),
        getAll<Station>('/admin/stations', {}, signal),
        getAll<FleetCharger>('/admin/fleet', {}, signal),
      ])
      return {
        organization: orgs.map((o) => ({ id: o.id, name: o.name })),
        station: stations.map((s) => ({ id: s.id, name: s.name })),
        connector: chargers.flatMap((c) => c.connectors.map((k) => ({ id: k.id, name: `${c.station_name} · ${c.identity} #${k.connector_no}` }))),
      }
    },
  })
}

function targetName(targets: ReturnType<typeof useTargets>['data'], tariff: Tariff): string {
  return targets?.[tariff.scope]?.find((x) => x.id === tariff.target_id)?.name ?? tariff.target_id
}

function NewTariff({ targets, onClose, onCreated }: { targets: ReturnType<typeof useTargets>['data']; onClose: () => void; onCreated: (id: string) => void }) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const [f, setF] = useState({ name: '', scope: 'organization' as TariffScope, target: '' })
  const create = useMutation({
    mutationFn: () => api.post<Tariff>('/admin/tariffs', { name: f.name.trim(), scope: f.scope, target_id: f.target }),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ['admin', 'tariffs'] })
      onCreated(res.id)
    },
  })
  const conflict = create.error instanceof ApiError && create.error.code === 'conflict'
  return (
    <ConfirmDialog open title={t('admin.tariff.add')} description={t('admin.tariff.createNote')} confirmLabel={t('admin.tariff.add')} busy={create.isPending} confirmDisabled={f.name.trim() === '' || f.target === ''} onCancel={onClose} onConfirm={() => create.mutate()}>
      <TextField label={t('admin.col.name')} value={f.name} onChange={(v) => setF({ ...f, name: v })} />
      <SelectField label={t('admin.tariff.scope')} value={f.scope} onChange={(v) => setF({ ...f, scope: v as TariffScope, target: '' })}>
        {SCOPES.map((s) => (
          <option key={s} value={s}>
            {t(`admin.tariff.scopes.${s}`)}
          </option>
        ))}
      </SelectField>
      <SelectField label={t('admin.tariff.target')} value={f.target} onChange={(v) => setF({ ...f, target: v })}>
        <option value="">{t('admin.choose')}</option>
        {(targets?.[f.scope] ?? []).map((x) => (
          <option key={x.id} value={x.id}>
            {x.name}
          </option>
        ))}
      </SelectField>
      <FormError>{conflict ? t('admin.errors.tariff_conflict') : create.error ? adminError(t, create.error) : undefined}</FormError>
    </ConfirmDialog>
  )
}

function EditTariff({ tariff, onClose }: { tariff: Tariff; onClose: () => void }) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const toast = useToast()
  const [name, setName] = useState(tariff.name)
  const [enabled, setEnabled] = useState(tariff.enabled)
  const save = useMutation({
    mutationFn: () => api.patch(`/admin/tariffs/${encodeURIComponent(tariff.id)}`, { name: name.trim(), enabled }),
    onSuccess: () => {
      toast.show({ message: t('admin.station.saved'), tone: 'success' })
      onClose()
      void qc.invalidateQueries({ queryKey: ['admin'] })
    },
  })
  return (
    <ConfirmDialog open title={t('admin.tariff.editTitle')} confirmLabel={t('admin.save')} busy={save.isPending} confirmDisabled={name.trim() === '' || (name.trim() === tariff.name && enabled === tariff.enabled)} onCancel={onClose} onConfirm={() => save.mutate()}>
      <TextField label={t('admin.col.name')} value={name} onChange={setName} />
      <CheckField label={t('admin.station.enabled')} hint={t('admin.tariff.enabledHint')} checked={enabled} onChange={setEnabled} />
      <FormError>{save.error ? adminError(t, save.error) : undefined}</FormError>
    </ConfirmDialog>
  )
}

function NewPrice({ tariffId, onClose }: { tariffId: string; onClose: () => void }) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const toast = useToast()
  const [f, setF] = useState({ price: '', vat: '18', minutes: '240', kwh: '60', from: '', to: '' })
  const [inclusive, setInclusive] = useState(true)
  const set = (k: keyof typeof f) => (v: string) => setF({ ...f, [k]: v })
  const price = parseScaled(f.price, 0)
  const vat = parseScaled(f.vat, 2)
  const vatOk = vat !== null && vat <= 10_000
  const minutes = parseScaled(f.minutes, 0)
  const wh = parseScaled(f.kwh, 3)
  const periodOk = periodValid(f.from, f.to)
  const add = useMutation({
    mutationFn: () =>
      api.post(`/admin/tariffs/${encodeURIComponent(tariffId)}/versions`, {
        sell_per_kwh: price,
        vat_bps: vat,
        tax_inclusive: inclusive,
        max_session_minutes: minutes,
        max_session_wh: wh,
        ...(f.from ? { valid_from: kigaliIso(f.from) } : {}),
        ...(f.to ? { valid_to: kigaliIso(f.to) } : {}),
      }),
    onSuccess: () => {
      toast.show({ message: t('admin.station.saved'), tone: 'success' })
      onClose()
      void qc.invalidateQueries({ queryKey: ['admin', 'tariff', tariffId] })
    },
  })
  return (
    <ConfirmDialog open title={t('admin.tariff.addPrice')} description={t('admin.tariff.addPriceDesc')} confirmLabel={t('admin.tariff.addPrice')} busy={add.isPending} confirmDisabled={price === null || !vatOk || !minutes || !wh || !periodOk} onCancel={onClose} onConfirm={() => add.mutate()}>
      <TextField label={t('admin.tariff.perKwh')} inputMode="numeric" value={f.price} error={f.price !== '' && price === null && t('admin.tariff.wholeInvalid')} onChange={set('price')} />
      <TextField label={t('admin.tariff.vat')} inputMode="decimal" value={f.vat} error={!vatOk && t('admin.tariff.percentInvalid')} onChange={set('vat')} />
      <CheckField label={t('admin.tariff.taxInclusive')} checked={inclusive} onChange={setInclusive} />
      <TextField label={t('admin.tariff.maxMinutes')} inputMode="numeric" value={f.minutes} error={!minutes && t('admin.tariff.positiveInvalid')} onChange={set('minutes')} />
      <TextField label={t('admin.tariff.maxKwh')} inputMode="decimal" value={f.kwh} error={!wh && t('admin.tariff.energyInvalid')} onChange={set('kwh')} />
      <TextField label={t('admin.tariff.from')} optional type="datetime-local" hint={t('admin.tariff.fromHint')} value={f.from} onChange={set('from')} />
      <TextField label={t('admin.tariff.to')} optional type="datetime-local" hint={t('admin.tariff.toHint')} error={!periodOk && t('admin.tariff.toInvalid')} value={f.to} onChange={set('to')} />
      <FormError>{add.error ? adminError(t, add.error) : undefined}</FormError>
    </ConfirmDialog>
  )
}

function ClosePrice({ tariffId, version, onClose }: { tariffId: string; version: TariffVersion; onClose: () => void }) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const toast = useToast()
  const [to, setTo] = useState('')
  const end = kigaliIso(to)
  const ok = end !== undefined && periodValid('', to) && Date.parse(end) > Date.parse(version.valid_from)
  const close = useMutation({
    mutationFn: () => api.patch(`/admin/tariffs/${encodeURIComponent(tariffId)}/versions/${encodeURIComponent(version.id)}`, { valid_to: end }),
    onSuccess: () => {
      toast.show({ message: t('admin.station.saved'), tone: 'success' })
      onClose()
      void qc.invalidateQueries({ queryKey: ['admin', 'tariff', tariffId] })
    },
  })
  return (
    <ConfirmDialog open title={t('admin.tariff.closeTitle')} description={t('admin.tariff.closeDesc')} tone="danger" busy={close.isPending} confirmDisabled={!ok} onCancel={onClose} onConfirm={() => close.mutate()}>
      <TextField label={t('admin.tariff.to')} type="datetime-local" error={to !== '' && !ok && t('admin.tariff.toInvalid')} value={to} onChange={setTo} />
      <FormError>{close.error ? adminError(t, close.error) : undefined}</FormError>
    </ConfirmDialog>
  )
}

function TariffDetail({ id }: { id: string }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const targets = useTargets()
  const q = useQuery({ queryKey: ['admin', 'tariff', id], queryFn: async ({ signal }) => ({ tariff: await api.get<Tariff>(`/admin/tariffs/${encodeURIComponent(id)}`, { signal }), at: Date.now() }) })
  const [dialog, setDialog] = useState<'edit' | 'price' | TariffVersion | null>(null)
  const back = <BackLink to="/admin/tariffs">{t('nav.tariffs')}</BackLink>
  if (q.isPending) return <TableSkeleton />
  if (q.isError)
    return (
      <>
        {back}
        <ErrorState title={t('admin.loadFailed')} message={adminError(t, q.error)} onRetry={() => void q.refetch()} />
      </>
    )
  const { tariff, at } = q.data
  const versions = tariff.versions ?? []
  const states = periodStates(versions, at)
  const current = versions.find((v) => states.get(v.id) === 'current')
  const close = () => setDialog(null)
  return (
    <>
      {back}
      <PageHeader
        title={tariff.name}
        actions={
          <>
            <Button variant="outline" onClick={() => setDialog('edit')}>
              {t('admin.edit')}
            </Button>
            <Button onClick={() => setDialog('price')}>{t('admin.tariff.addPrice')}</Button>
          </>
        }
      />
      <div className="grid gap-4 xl:grid-cols-12 xl:gap-5">
        <section className="brand-panel relative animate-rise overflow-hidden rounded-tile p-6 text-white md:p-8 xl:col-span-7">
          <Cable className="pointer-events-none absolute -right-10 -bottom-3 w-96 max-w-full opacity-70" />
          <div className="relative pb-16">
            {current ? (
              <>
                <Kpi inverse big label={`${t('admin.tariff.perKwh')} · ${t('admin.tariff.state.current')}`} value={formatRwfParts(current.sell_per_kwh, lng).value} unit="RWF" />
                <p className="mt-3 text-sm text-slate-200">{t(current.tax_inclusive ? 'admin.tariff.inclVat' : 'admin.tariff.exclVat', { vat: formatBpsPercent(current.vat_bps, lng) })}</p>
              </>
            ) : (
              <p className="font-display text-2xl font-semibold">{t('admin.tariff.noPrice')}</p>
            )}
          </div>
        </section>
        <Card className="animate-rise xl:col-span-5">
          <dl>
            <Row label={t('admin.col.status')}>
              <Badge tone={tariff.enabled ? 'success' : 'neutral'}>{tariff.enabled ? t('admin.station.enabled') : t('admin.station.disabled')}</Badge>
            </Row>
            <Row label={t(`admin.tariff.scopes.${tariff.scope}`)}>{targetName(targets.data, tariff)}</Row>
            {current && <Row label={t('admin.tariff.limits')}>{`${t('admin.tariff.minutes', { count: current.max_session_minutes })}, ${formatKwh(current.max_session_wh, lng)}`}</Row>}
          </dl>
        </Card>
      </div>
      {versions.length > 0 && <SectionHeader count={versions.length}>{t('admin.tariff.prices')}</SectionHeader>}
      {versions.length > 0 && (
        <DataTable
          label={t('admin.tariff.prices')}
          rows={versions}
          rowKey={(v) => v.id}
          columns={[
            { key: 'st', header: t('admin.col.status'), cell: (v) => <PeriodBadge state={states.get(v.id) ?? 'ended'} /> },
            {
              key: 'p',
              header: t('admin.tariff.perKwh'),
              cell: (v) => (
                <>
                  <span className="tabular font-semibold">{formatRwf(v.sell_per_kwh, lng)}</span>
                  <div className="text-xs text-slate-600">{t(v.tax_inclusive ? 'admin.tariff.inclVat' : 'admin.tariff.exclVat', { vat: formatBpsPercent(v.vat_bps, lng) })}</div>
                </>
              ),
            },
            { key: 'l', header: t('admin.tariff.limits'), cell: (v) => `${t('admin.tariff.minutes', { count: v.max_session_minutes })}, ${formatKwh(v.max_session_wh, lng)}` },
            { key: 'd', header: t('admin.agreement.period'), cell: (v) => <span className="tabular text-xs">{`${formatDateTime(v.valid_from, lng)} – ${formatDateTime(v.valid_to, lng) || t('admin.agreement.noEnd')}`}</span> },
            {
              key: 'a',
              header: t('admin.col.actions'),
              cell: (v) =>
                v.valid_to === null ? (
                  <Button size="sm" variant="outline" onClick={() => setDialog(v)}>
                    {t('admin.tariff.close')}
                  </Button>
                ) : null,
            },
          ]}
        />
      )}
      {dialog === 'edit' && <EditTariff tariff={tariff} onClose={close} />}
      {dialog === 'price' && <NewPrice tariffId={id} onClose={close} />}
      {dialog !== null && typeof dialog === 'object' && <ClosePrice tariffId={id} version={dialog} onClose={close} />}
    </>
  )
}

function TariffList({ onOpen }: { onOpen: (id: string) => void }) {
  const { t } = useTranslation()
  const targets = useTargets()
  const paged = usePaged<Tariff>('tariffs', '/admin/tariffs')
  const [adding, setAdding] = useState(false)
  return (
    <>
      <PageHeader title={t('nav.tariffs')} subtitle={t('admin.tariff.intro')} actions={<Button onClick={() => setAdding(true)}><Plus aria-hidden="true" />{t('admin.tariff.add')}</Button>} />
      <PagedView paged={paged} empty={t('admin.tariff.empty')}>
        {(rows) => (
          <ul aria-label={t('nav.tariffs')} className="grid gap-4 md:grid-cols-2 xl:grid-cols-3 xl:gap-5">
            {rows.map((r, i) => {
              const { icon: Icon, tint } = SCOPE_LOOK[r.scope]
              return (
                <Reveal as="li" key={r.id} delay={(i % 3) * 70}>
                  <Card lift className="group relative flex h-full flex-col">
                    <div className="flex items-start justify-between gap-3">
                      <span aria-hidden="true" className={cn('inline-flex size-14 items-center justify-center rounded-full text-navy-900', tint)}>
                        <Icon className="size-6" />
                      </span>
                      <Badge tone={r.enabled ? 'success' : 'neutral'}>{r.enabled ? t('admin.station.enabled') : t('admin.station.disabled')}</Badge>
                    </div>
                    <h2 className="mt-4 text-xl font-semibold tracking-tight text-navy-900">
                      {/* The whole card opens the tariff. */}
                      <Link to={`/admin/tariffs?id=${encodeURIComponent(r.id)}`} className={cn('after:absolute after:inset-0 after:rounded-tile', focusRing)}>
                        {r.name}
                      </Link>
                    </h2>
                    <div className="mt-auto flex items-end justify-between gap-3 pt-5">
                      <div className="min-w-0">
                        <p className="text-xs text-slate-600">{t(`admin.tariff.scopes.${r.scope}`)}</p>
                        <p className="text-sm font-medium text-navy-900">{targetName(targets.data, r)}</p>
                      </div>
                      <span aria-hidden="true" className="inline-flex size-11 shrink-0 items-center justify-center rounded-full bg-canvas text-navy-900 transition-colors duration-200 group-hover:bg-navy-900 group-hover:text-white">
                        <ArrowUpRight className="size-5" />
                      </span>
                    </div>
                  </Card>
                </Reveal>
              )
            })}
          </ul>
        )}
      </PagedView>
      {adding && <NewTariff targets={targets.data} onClose={() => setAdding(false)} onCreated={onOpen} />}
    </>
  )
}

/** /admin/tariffs: what customers pay per kWh; `?id=` opens one with its prices over time. */
export default function Tariffs() {
  const [params, setParams] = useSearchParams()
  const id = params.get('id')
  return id ? <TariffDetail key={id} id={id} /> : <TariffList onOpen={(tid) => setParams({ id: tid })} />
}
