import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useAuth } from '../../app/auth.store'
import { Badge } from '../../components/Badge'
import { MapPinned, Pencil, Plus, QrCode } from 'lucide-react'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { ConfirmDialog } from '../../components/ConfirmDialog'
import { Field, TextInput, inputClass } from '../../components/Field'
import { FormError } from '../../components/FormError'
import { PageHeader } from '../../components/PageHeader'
import { Reveal } from '../../components/Reveal'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { cn } from '../../lib/cn'
import { saveBlob } from '../../lib/download'
import { adminError, useTranslation } from './i18n'
import { EditStationDialog } from './StationForm'
import type { Organization, Station } from './types'
import { usePaged } from './usePaged'
import { PagedView } from './ui'

type Pending = { kind: 'qr' | 'toggle'; station: Station } | { kind: 'create' } | null

/** /admin/stations: the list, add a station, enable or disable it, and issue its QR sticker (which replaces the old one). */
export default function Stations() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const toast = useToast()
  const canWrite = useAuth((s) => s.user?.permissions.includes('stations:write') ?? false)
  const paged = usePaged<Station>('stations', '/admin/stations')
  const orgs = useQuery({ queryKey: ['admin', 'orgs-pick'], enabled: canWrite, queryFn: ({ signal }) => api.get<Organization[]>('/admin/organizations?limit=100', { signal }) })
  const [pending, setPending] = useState<Pending>(null)
  const [editing, setEditing] = useState<Station | null>(null)
  const [form, setForm] = useState({ name: '', address: '', lat: '', lng: '', organization_id: '' })

  const run = useMutation({
    mutationFn: async (p: Exclude<Pending, null>) => {
      if (p.kind === 'qr') {
        const png = await api.postBlob(`/admin/stations/${encodeURIComponent(p.station.id)}/qr`)
        saveBlob(png, `qr-${p.station.name}.png`)
        return
      }
      if (p.kind === 'toggle') return api.patch(`/admin/stations/${encodeURIComponent(p.station.id)}`, { enabled: !p.station.enabled })
      return api.post('/admin/stations', { organization_id: form.organization_id, name: form.name.trim(), address: form.address.trim(), lat: Number(form.lat), lng: Number(form.lng), enabled: true })
    },
    onSuccess: () => {
      toast.show({ message: pending?.kind === 'qr' ? t('admin.station.qrDone') : t('admin.station.saved'), tone: 'success' })
      setPending(null)
      void qc.invalidateQueries({ queryKey: ['admin'] })
    },
  })

  const lat = Number(form.lat)
  const lng = Number(form.lng)
  const createOk = form.name.trim() !== '' && form.organization_id !== '' && form.lat.trim() !== '' && form.lng.trim() !== '' && Number.isFinite(lat) && Number.isFinite(lng) && Math.abs(lat) <= 90 && Math.abs(lng) <= 180
  const cancel = () => {
    run.reset()
    setPending(null)
  }

  return (
    <>
      <PageHeader
        title={t('nav.stations')}
        actions={
          canWrite ? (
            <Button onClick={() => setPending({ kind: 'create' })}>
              <Plus aria-hidden="true" />
              {t('admin.station.add')}
            </Button>
          ) : undefined
        }
      />
      <PagedView paged={paged} empty={t('admin.stationsEmpty')}>
        {(rows) => (
          <ul aria-label={t('nav.stations')} className="grid gap-4 md:grid-cols-2 xl:grid-cols-3 xl:gap-5">
            {rows.map((r, i) => (
              <Reveal as="li" key={r.id} delay={(i % 3) * 70}>
                <Card lift className="flex h-full flex-col">
                  <div className="flex items-start justify-between gap-3">
                    <span aria-hidden="true" className={cn('inline-flex size-14 items-center justify-center rounded-full text-navy-900', r.enabled ? 'bg-butter' : 'bg-canvas')}>
                      <MapPinned className="size-6" />
                    </span>
                    <Badge tone={r.enabled ? 'success' : 'neutral'}>{r.enabled ? t('admin.station.enabled') : t('admin.station.disabled')}</Badge>
                  </div>
                  <h2 className="mt-4 text-xl font-semibold tracking-tight text-navy-900">{r.name}</h2>
                  <p className="mt-0.5 text-sm text-slate-600">{r.address}</p>
                  {canWrite && (
                    <div className="mt-auto flex flex-wrap gap-2 pt-6">
                      <Button size="sm" variant="outline" onClick={() => setEditing(r)}>
                        <Pencil aria-hidden="true" />
                        {t('admin.station.edit')}
                      </Button>
                      <Button size="sm" variant="secondary" onClick={() => setPending({ kind: 'qr', station: r })}>
                        <QrCode aria-hidden="true" />
                        {t('admin.station.qr')}
                      </Button>
                      <Button size="sm" variant="outline" onClick={() => setPending({ kind: 'toggle', station: r })}>
                        {r.enabled ? t('admin.station.disable') : t('admin.station.enable')}
                      </Button>
                    </div>
                  )}
                </Card>
              </Reveal>
            ))}
          </ul>
        )}
      </PagedView>

      {editing && <EditStationDialog key={editing.id} station={editing} onClose={() => setEditing(null)} />}
      <ConfirmDialog
        open={pending !== null}
        title={pending?.kind === 'qr' ? t('admin.station.qrTitle') : pending?.kind === 'create' ? t('admin.station.add') : pending?.kind === 'toggle' && pending.station.enabled ? t('admin.station.disableTitle') : t('admin.station.enableTitle')}
        description={pending?.kind === 'qr' ? t('admin.station.qrDesc') : pending?.kind === 'toggle' ? t('admin.station.toggleDesc') : undefined}
        confirmLabel={pending?.kind === 'qr' ? t('admin.station.qrConfirm') : t('common.confirm')}
        tone={pending?.kind === 'qr' ? 'danger' : 'primary'}
        busy={run.isPending}
        confirmDisabled={pending?.kind === 'create' && !createOk}
        onCancel={cancel}
        onConfirm={() => pending && run.mutate(pending)}
      >
        {pending?.kind === 'create' && (
          <>
            <Field label={t('admin.station.org')}>
              {(c) => (
                <select {...c} className={inputClass} value={form.organization_id} onChange={(e) => setForm({ ...form, organization_id: e.target.value })}>
                  <option value="">{t('admin.station.chooseOrg')}</option>
                  {(orgs.data ?? []).map((o) => (
                    <option key={o.id} value={o.id}>
                      {o.name}
                    </option>
                  ))}
                </select>
              )}
            </Field>
            <Field label={t('admin.station.name')}>{(c) => <TextInput {...c} value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} />}</Field>
            <Field label={t('admin.station.address')} optional>
              {(c) => <TextInput {...c} value={form.address} onChange={(e) => setForm({ ...form, address: e.target.value })} />}
            </Field>
            <div className="grid grid-cols-2 gap-3">
              <Field label={t('admin.station.lat')}>{(c) => <TextInput {...c} inputMode="decimal" value={form.lat} onChange={(e) => setForm({ ...form, lat: e.target.value })} />}</Field>
              <Field label={t('admin.station.lng')}>{(c) => <TextInput {...c} inputMode="decimal" value={form.lng} onChange={(e) => setForm({ ...form, lng: e.target.value })} />}</Field>
            </div>
          </>
        )}
        <FormError>{run.error ? adminError(t, run.error) : undefined}</FormError>
      </ConfirmDialog>
    </>
  )
}
