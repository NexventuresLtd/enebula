import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ConfirmDialog } from '../../components/ConfirmDialog'
import { Field, TextInput } from '../../components/Field'
import { FormError } from '../../components/FormError'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { adminError, useTranslation } from './i18n'
import type { Organization } from './types'

/** Rename an organization, move it, or switch it off and on. Its kind never changes. */
export function EditOrganizationDialog({ organization, onClose }: { organization: Organization; onClose: () => void }) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const toast = useToast()
  const [name, setName] = useState(organization.name)
  const [city, setCity] = useState(organization.city ?? '')
  const [enabled, setEnabled] = useState(organization.enabled)
  const save = useMutation({
    mutationFn: () => api.patch(`/admin/organizations/${encodeURIComponent(organization.id)}`, { name: name.trim(), city: city.trim(), enabled }),
    onSuccess: () => {
      toast.show({ message: t('admin.station.saved'), tone: 'success' })
      void qc.invalidateQueries({ queryKey: ['admin'] })
      onClose()
    },
  })
  return (
    <ConfirmDialog open title={t('admin.org.editTitle')} confirmLabel={t('admin.save')} busy={save.isPending} confirmDisabled={name.trim() === ''} onCancel={onClose} onConfirm={() => save.mutate()}>
      <Field label={t('admin.col.name')}>{(c) => <TextInput {...c} value={name} onChange={(e) => setName(e.target.value)} />}</Field>
      <Field label={t('admin.org.city')} optional>
        {(c) => <TextInput {...c} value={city} onChange={(e) => setCity(e.target.value)} />}
      </Field>
      <label className="flex min-h-11 items-center gap-3 text-sm font-medium text-slate-800">
        <input type="checkbox" className="size-5 accent-brand-700" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
        {t('admin.org.active')}
      </label>
      <FormError>{save.error ? adminError(t, save.error) : undefined}</FormError>
    </ConfirmDialog>
  )
}
