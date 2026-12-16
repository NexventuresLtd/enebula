import { useState, type FormEvent } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useAuth } from '../../app/auth.store'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Field, TextInput } from '../../components/Field'
import { FormError } from '../../components/FormError'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { configKey, useConfig } from '../../lib/config'
import { formatRwf } from '../../lib/format'
import { adminError, useTranslation } from './i18n'

/** The smallest top-up a customer can make, changed by whoever sets prices. */
export function MinimumTopup() {
  const { t, i18n } = useTranslation()
  const allowed = useAuth((s) => s.user?.permissions.includes('tariffs:write') ?? false)
  const { config, isSettled, isFallback } = useConfig()
  const qc = useQueryClient()
  const toast = useToast()
  const [typed, setTyped] = useState('')
  const save = useMutation({
    mutationFn: (amount: number) => api.put('/admin/settings/min-topup', { amount }),
    onSuccess: () => {
      toast.show({ message: t('admin.station.saved'), tone: 'success' })
      setTyped('')
      void qc.invalidateQueries({ queryKey: configKey })
    },
  })
  if (!allowed) return null
  const amount = Number(typed)
  const ok = typed !== '' && amount >= 1 && amount <= 1_000_000
  const now = isSettled && !isFallback ? formatRwf(config.min_topup_rwf, i18n.resolvedLanguage ?? i18n.language) : '—'

  return (
    <Card tint="butter" className="mb-4 xl:mb-5">
      <h2 className="text-xl font-semibold tracking-tight text-navy-900">{t('admin.minTopup.title')}</h2>
      <p className="mt-1 mb-3 text-sm text-slate-700">{t('admin.minTopup.current', { amount: now })}</p>
      <form
        noValidate
        onSubmit={(e: FormEvent) => {
          e.preventDefault()
          if (ok) save.mutate(amount)
        }}
        className="flex flex-wrap items-end gap-3"
      >
        <Field label={t('admin.minTopup.label')} className="mb-0 w-60 max-w-full">
          {(c) => <TextInput {...c} inputMode="numeric" value={typed} onChange={(e) => setTyped(e.target.value.replace(/\D/g, '').slice(0, 7))} />}
        </Field>
        <Button type="submit" busy={save.isPending} disabled={!ok}>
          {t('admin.save')}
        </Button>
      </form>
      <FormError>{save.error ? adminError(t, save.error) : undefined}</FormError>
    </Card>
  )
}
