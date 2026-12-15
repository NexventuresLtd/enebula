import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button } from '../../components/Button'
import { ConfirmDialog } from '../../components/ConfirmDialog'
import { FormError } from '../../components/FormError'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { CheckField, SelectField, TextField } from './fields'
import { adminError, useTranslation } from './i18n'
import { formatScaled, parseScaled } from './numbers'
import type { Connector, FleetCharger, Station } from './types'
import { getAll } from './usePaged'

const PROTOCOLS = [
  ['ocpp1.6', 'OCPP 1.6'],
  ['ocpp2.0.1', 'OCPP 2.0.1'],
  ['simulator', 'Simulator'],
] as const
const TYPES = ['GBT_AC', 'GBT_DC', 'CCS2', 'TYPE2', 'CHADEMO'] as const
const MAX_CENTI_KW = 9_999_999

/** Kilowatts as typed, or null when not from 0.01 to 99,999.99. */
function readKw(text: string): number | null {
  const centi = parseScaled(text, 2)
  return centi !== null && centi > 0 && centi <= MAX_CENTI_KW ? centi / 100 : null
}
const kwText = (kw: number | null) => (kw === null ? '' : formatScaled(Math.round(kw * 100), 2))

interface ConnectorRow {
  key: number
  no: string
  type: string
  kw: string
}

/** A new charger with its connectors. `onCreated` gets the connection password, which the API never gives again. */
export function NewChargerDialog({ onClose, onCreated }: { onClose: () => void; onCreated: (identity: string, password: string) => void }) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const stations = useQuery({ queryKey: ['admin', 'stations-all'], queryFn: ({ signal }) => getAll<Station>('/admin/stations', {}, signal) })
  const [f, setF] = useState({ station_id: '', identity: '', name: '', protocol: 'ocpp1.6', simulated: false, rated: '' })
  const [rows, setRows] = useState<ConnectorRow[]>([{ key: 1, no: '1', type: 'GBT_AC', kw: '' }])
  const setRow = (key: number, over: Partial<ConnectorRow>) => setRows(rows.map((r) => (r.key === key ? { ...r, ...over } : r)))

  const identity = f.identity.trim()
  const identityOk = /^[A-Za-z0-9._-]{3,40}$/.test(identity)
  const rated = readKw(f.rated)
  const numbers = rows.map((r) => parseScaled(r.no, 0))
  const numberOk = (i: number) => {
    const n = numbers[i]
    return n != null && n >= 1 && n <= 99 && numbers.indexOf(n) === i
  }
  const ok = f.station_id !== '' && identityOk && f.name.trim() !== '' && rated !== null && rows.every((r, i) => numberOk(i) && (r.kw.trim() === '' || readKw(r.kw) !== null))

  const create = useMutation({
    gcTime: 0, // the answer holds a password: do not keep it
    mutationFn: () =>
      api.post<{ charger: { identity: string }; ocpp_password: string }>('/admin/chargers', {
        station_id: f.station_id,
        identity,
        name: f.name.trim(),
        protocol: f.protocol,
        is_simulated: f.simulated,
        rated_kw: rated,
        connectors: rows.map((r, i) => ({ connector_no: numbers[i], type: r.type, max_power_kw: r.kw.trim() === '' ? null : readKw(r.kw) })),
      }),
    onSuccess: (res) => {
      onCreated(res.charger.identity, res.ocpp_password)
      void qc.invalidateQueries({ queryKey: ['admin'] })
    },
  })

  return (
    <ConfirmDialog open title={t('admin.charger.add')} confirmLabel={t('admin.charger.add')} busy={create.isPending} confirmDisabled={!ok} onCancel={onClose} onConfirm={() => create.mutate()}>
      <SelectField label={t('admin.col.station')} value={f.station_id} onChange={(v) => setF({ ...f, station_id: v })}>
        <option value="">{t('admin.choose')}</option>
        {(stations.data ?? []).map((s) => (
          <option key={s.id} value={s.id}>
            {s.name}
          </option>
        ))}
      </SelectField>
      <TextField label={t('admin.charger.identity')} hint={t('admin.charger.identityHint')} value={f.identity} onChange={(v) => setF({ ...f, identity: v })} />
      <TextField label={t('admin.col.name')} value={f.name} onChange={(v) => setF({ ...f, name: v })} />
      <SelectField label={t('admin.charger.protocol')} value={f.protocol} onChange={(v) => setF({ ...f, protocol: v, simulated: v === 'simulator' || f.simulated })}>
        {PROTOCOLS.map(([v, name]) => (
          <option key={v} value={v}>
            {name}
          </option>
        ))}
      </SelectField>
      <CheckField label={t('admin.charger.simulatedField')} hint={t('admin.charger.simulatedHint')} checked={f.simulated} onChange={(v) => setF({ ...f, simulated: v })} />
      <TextField label={t('admin.charger.rated')} inputMode="decimal" value={f.rated} error={f.rated !== '' && rated === null && t('admin.charger.ratedInvalid')} onChange={(v) => setF({ ...f, rated: v })} />
      {rows.map((r, i) => (
        <fieldset key={r.key} className="mb-4 rounded-lg border border-slate-200 p-3">
          <legend className="px-1 text-sm font-semibold text-navy-900">{t('admin.charger.connectorNo', { number: r.no })}</legend>
          <ConnectorFields value={r} numberError={!numberOk(i)} onChange={(over) => setRow(r.key, over)} hint={t('admin.charger.maxPowerHint')} />
          {rows.length > 1 && (
            <Button size="sm" variant="ghost" aria-label={t('admin.charger.removeConnector', { number: r.no })} onClick={() => setRows(rows.filter((x) => x.key !== r.key))}>
              {t('admin.charger.removeConnector', { number: r.no })}
            </Button>
          )}
        </fieldset>
      ))}
      {rows.length < 10 && (
        <Button size="sm" variant="outline" onClick={() => setRows([...rows, { key: Math.max(...rows.map((r) => r.key)) + 1, no: String(Math.max(0, ...numbers.map((n) => n ?? 0)) + 1), type: rows[rows.length - 1]!.type, kw: '' }])}>
          {t('admin.charger.addConnector')}
        </Button>
      )}
      <FormError>{create.error ? adminError(t, create.error) : undefined}</FormError>
    </ConfirmDialog>
  )
}

function ConnectorFields({ value, numberError, hint, onChange }: { value: { no?: string; type: string; kw: string }; numberError?: boolean; hint: string; onChange: (over: { no?: string; type?: string; kw?: string }) => void }) {
  const { t } = useTranslation()
  return (
    <>
      {value.no !== undefined && <TextField label={t('admin.charger.number')} inputMode="numeric" value={value.no} error={numberError && t('admin.charger.numberInvalid')} onChange={(v) => onChange({ no: v })} />}
      <SelectField label={t('admin.charger.type')} value={value.type} onChange={(v) => onChange({ type: v })}>
        {TYPES.map((v) => (
          <option key={v} value={v}>
            {v.replace('_', ' ')}
          </option>
        ))}
      </SelectField>
      <TextField label={t('admin.charger.maxPower')} optional inputMode="decimal" hint={hint} value={value.kw} error={value.kw.trim() !== '' && readKw(value.kw) === null && t('admin.charger.ratedInvalid')} onChange={(v) => onChange({ kw: v })} />
    </>
  )
}

/** Edits what can change on a charger: never its ID or station. Sends only the fields that changed. */
export function EditChargerDialog({ charger: c, onClose }: { charger: FleetCharger; onClose: () => void }) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const toast = useToast()
  const [f, setF] = useState({ name: c.name, protocol: c.protocol, simulated: c.is_simulated, rated: kwText(c.rated_kw), enabled: c.enabled })
  const rated = readKw(f.rated)
  const patch = {
    ...(f.name.trim() !== c.name ? { name: f.name.trim() } : {}),
    ...(f.protocol !== c.protocol ? { protocol: f.protocol } : {}),
    ...(f.simulated !== c.is_simulated ? { is_simulated: f.simulated } : {}),
    ...(rated !== null && rated !== c.rated_kw ? { rated_kw: rated } : {}),
    ...(f.enabled !== c.enabled ? { enabled: f.enabled } : {}),
  }
  const save = useMutation({
    mutationFn: () => api.patch(`/admin/chargers/${encodeURIComponent(c.id)}`, patch),
    onSuccess: () => {
      toast.show({ message: t('admin.station.saved'), tone: 'success' })
      onClose()
      void qc.invalidateQueries({ queryKey: ['admin'] })
    },
  })
  return (
    <ConfirmDialog open title={t('admin.charger.editTitle')} confirmLabel={t('admin.save')} busy={save.isPending} confirmDisabled={f.name.trim() === '' || rated === null || Object.keys(patch).length === 0} onCancel={onClose} onConfirm={() => save.mutate()}>
      <TextField label={t('admin.col.name')} value={f.name} onChange={(v) => setF({ ...f, name: v })} />
      <SelectField label={t('admin.charger.protocol')} value={f.protocol} onChange={(v) => setF({ ...f, protocol: v })}>
        {PROTOCOLS.map(([v, name]) => (
          <option key={v} value={v}>
            {name}
          </option>
        ))}
      </SelectField>
      <TextField label={t('admin.charger.rated')} inputMode="decimal" value={f.rated} error={rated === null && t('admin.charger.ratedInvalid')} onChange={(v) => setF({ ...f, rated: v })} />
      <CheckField label={t('admin.charger.simulatedField')} hint={t('admin.charger.simulatedHint')} checked={f.simulated} onChange={(v) => setF({ ...f, simulated: v })} />
      <CheckField label={t('admin.charger.enabledField')} hint={t('admin.charger.enabledHint')} checked={f.enabled} onChange={(v) => setF({ ...f, enabled: v })} />
      <FormError>{save.error ? adminError(t, save.error) : undefined}</FormError>
    </ConfirmDialog>
  )
}

/** Adds a connector to a charger, or edits one (its number never changes). */
export function ConnectorDialog({ charger, connector: k, onClose }: { charger: FleetCharger; connector?: Connector; onClose: () => void }) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const toast = useToast()
  const used = charger.connectors.map((c) => c.connector_no)
  const [f, setF] = useState({ no: k ? undefined : String(Math.max(0, ...used) + 1), type: k?.type ?? 'GBT_AC', kw: kwText(k?.max_power_kw ?? null), enabled: k?.enabled ?? true })
  const no = f.no === undefined ? null : parseScaled(f.no, 0)
  const numberOk = k !== undefined || (no !== null && no >= 1 && no <= 99 && !used.includes(no))
  const kw = f.kw.trim() === '' ? null : readKw(f.kw)
  const kwOk = f.kw.trim() === '' || kw !== null
  const save = useMutation({
    mutationFn: () =>
      k
        ? api.patch(`/admin/connectors/${encodeURIComponent(k.id)}`, { type: f.type, enabled: f.enabled, ...(kw === null ? {} : { max_power_kw: kw }) })
        : api.post('/admin/connectors', { charger_id: charger.id, connector_no: no, type: f.type, max_power_kw: kw }),
    onSuccess: () => {
      toast.show({ message: t('admin.station.saved'), tone: 'success' })
      onClose()
      void qc.invalidateQueries({ queryKey: ['admin'] })
    },
  })
  return (
    <ConfirmDialog open title={k ? t('admin.charger.editConnector', { number: k.connector_no }) : t('admin.charger.addConnector')} confirmLabel={t('admin.save')} busy={save.isPending} confirmDisabled={!numberOk || !kwOk} onCancel={onClose} onConfirm={() => save.mutate()}>
      <ConnectorFields value={f} numberError={!numberOk} hint={k ? t('admin.charger.maxPowerKeep') : t('admin.charger.maxPowerHint')} onChange={(over) => setF({ ...f, ...over })} />
      {k && <CheckField label={t('admin.charger.enabledField')} hint={t('admin.charger.enabledHint')} checked={f.enabled} onChange={(v) => setF({ ...f, enabled: v })} />}
      <FormError>{save.error ? adminError(t, save.error) : undefined}</FormError>
    </ConfirmDialog>
  )
}
