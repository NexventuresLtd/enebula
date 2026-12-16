import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ConfirmDialog } from '../../components/ConfirmDialog'
import { Field, TextInput, inputClass } from '../../components/Field'
import { FormError } from '../../components/FormError'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { adminError, useTranslation } from './i18n'
import type { Station } from './types'

const DAYS = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'] as const
type Hours = 'keep' | 'always' | 'daily'

/** Change a station: what it is called, where it is, what it offers and when it opens. */
export function EditStationDialog({ station, onClose }: { station: Station; onClose: () => void }) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const toast = useToast()
  const [form, setForm] = useState({
    name: station.name,
    address: station.address,
    description: station.description ?? '',
    lat: String(station.lat),
    lng: String(station.lng),
    amenities: (station.amenities ?? []).join(', '),
  })
  const [hours, setHours] = useState<Hours>('keep')
  const [open, setOpen] = useState('08:00')
  const [close, setClose] = useState('22:00')
  const set = (key: keyof typeof form) => (e: { target: { value: string } }) => setForm({ ...form, [key]: e.target.value })

  const save = useMutation({
    mutationFn: () => {
      const day = { open, close }
      return api.patch(`/admin/stations/${encodeURIComponent(station.id)}`, {
        name: form.name.trim(),
        address: form.address.trim(),
        description: form.description.trim(),
        lat: Number(form.lat),
        lng: Number(form.lng),
        amenities: form.amenities.split(',').map((a) => a.trim()).filter(Boolean),
        ...(hours === 'always' ? { opening_hours: { '24h': true } } : {}),
        ...(hours === 'daily' ? { opening_hours: Object.fromEntries(DAYS.map((d) => [d, day])) } : {}),
      })
    },
    onSuccess: () => {
      toast.show({ message: t('admin.station.saved'), tone: 'success' })
      void qc.invalidateQueries({ queryKey: ['admin'] })
      onClose()
    },
  })

  const inRange = (v: string, max: number) => v.trim() !== '' && Math.abs(Number(v)) <= max
  const ok = form.name.trim() !== '' && inRange(form.lat, 90) && inRange(form.lng, 180) && (hours !== 'daily' || open < close)

  return (
    <ConfirmDialog open title={t('admin.station.editTitle')} confirmLabel={t('admin.save')} busy={save.isPending} confirmDisabled={!ok} onCancel={onClose} onConfirm={() => save.mutate()}>
      <Field label={t('admin.station.name')}>{(c) => <TextInput {...c} value={form.name} onChange={set('name')} />}</Field>
      <Field label={t('admin.station.address')} optional>
        {(c) => <TextInput {...c} value={form.address} onChange={set('address')} />}
      </Field>
      <Field label={t('admin.station.description')} optional>
        {(c) => <textarea {...c} rows={3} className={inputClass} value={form.description} onChange={set('description')} />}
      </Field>
      <div className="grid grid-cols-2 gap-3">
        <Field label={t('admin.station.lat')}>{(c) => <TextInput {...c} inputMode="decimal" value={form.lat} onChange={set('lat')} />}</Field>
        <Field label={t('admin.station.lng')}>{(c) => <TextInput {...c} inputMode="decimal" value={form.lng} onChange={set('lng')} />}</Field>
      </div>
      <Field label={t('admin.station.amenities')} hint={t('admin.station.amenitiesHint')} optional>
        {(c) => <TextInput {...c} value={form.amenities} onChange={set('amenities')} />}
      </Field>
      <Field label={t('admin.station.hours')}>
        {(c) => (
          <select {...c} className={inputClass} value={hours} onChange={(e) => setHours(e.target.value as Hours)}>
            <option value="keep">{t('admin.station.hoursKeep')}</option>
            <option value="always">{t('admin.station.hours24')}</option>
            <option value="daily">{t('admin.station.hoursDaily')}</option>
          </select>
        )}
      </Field>
      {hours === 'daily' && (
        <div className="grid grid-cols-2 gap-3">
          <Field label={t('admin.station.opens')}>{(c) => <TextInput {...c} type="time" value={open} onChange={(e) => setOpen(e.target.value)} />}</Field>
          <Field label={t('admin.station.closes')}>{(c) => <TextInput {...c} type="time" value={close} onChange={(e) => setClose(e.target.value)} />}</Field>
        </div>
      )}
      <FormError>{save.error ? adminError(t, save.error) : undefined}</FormError>
    </ConfirmDialog>
  )
}
