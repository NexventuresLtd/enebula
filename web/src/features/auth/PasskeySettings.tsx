import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { Fingerprint, Trash2 } from 'lucide-react'
import { useAuth } from '../../app/auth.store'
import { Button } from '../../components/Button'
import { Card, SectionHeader } from '../../components/Card'
import { ConfirmDialog } from '../../components/ConfirmDialog'
import { Field, TextInput } from '../../components/Field'
import { FormError } from '../../components/FormError'
import { SecretInput } from '../../components/SecretInput'
import { api } from '../../lib/api'
import { useConfig } from '../../lib/config'
import { errorMessage } from '../../lib/errors'
import { formatDateTime } from '../../lib/format'
import { addPasskey, isCancelled, passkeysSupported, type PasskeyInfo } from '../../lib/webauthn'

/** The account's passkeys: see them, add this device, remove one. */
export function PasskeySettings() {
  const { t, i18n } = useTranslation()
  const { config } = useConfig()
  const user = useAuth((s) => s.user)
  const qc = useQueryClient()
  const [password, setPassword] = useState('')
  const [name, setName] = useState('')
  const [removing, setRemoving] = useState<PasskeyInfo | null>(null)
  const enabled = config.auth.passkey === true && passkeysSupported()
  const list = useQuery({ queryKey: ['passkeys', user?.id], enabled, queryFn: ({ signal }) => api.get<PasskeyInfo[]>('/auth/passkeys', { signal }) })
  const refresh = () => qc.invalidateQueries({ queryKey: ['passkeys'] })
  const add = useMutation({
    gcTime: 0, // the variables hold the password
    mutationFn: () => addPasskey(password, name.trim()),
    onSuccess: () => {
      setPassword('')
      setName('')
      void refresh()
    },
  })
  const remove = useMutation({
    mutationFn: (id: string) => api.delete(`/auth/passkeys/${encodeURIComponent(id)}`),
    onSuccess: () => {
      setRemoving(null)
      void refresh()
    },
  })
  if (!enabled || !user) return null
  const day = (v: string) => formatDateTime(v, i18n.resolvedLanguage ?? 'en')

  return (
    <section aria-labelledby="passkeys-heading" className="mt-10">
      <SectionHeader count={list.data?.length}>
        <span id="passkeys-heading">{t('passkey.title')}</span>
      </SectionHeader>
      <Card>
        <p className="mb-4 text-sm text-slate-600">{t('passkey.body')}</p>
        {(list.data?.length ?? 0) > 0 && (
          <ul className="mb-4 divide-y divide-slate-200/70">
            {list.data!.map((k) => (
              <li key={k.id} className="flex items-center gap-3 py-3">
                <span aria-hidden="true" className="inline-flex size-11 shrink-0 items-center justify-center rounded-full bg-mint text-navy-900">
                  <Fingerprint className="size-5" />
                </span>
                <div className="min-w-0 flex-1">
                  <p className="truncate font-semibold text-navy-900">{k.name || t('passkey.unnamed')}</p>
                  <p className="text-xs text-slate-600">
                    {t('passkey.added', { date: day(k.created_at) })}
                    {k.last_used_at && ` · ${t('passkey.used', { date: day(k.last_used_at) })}`}
                  </p>
                </div>
                <Button size="sm" variant="outline" onClick={() => setRemoving(k)} aria-label={t('passkey.removeNamed', { name: k.name || t('passkey.unnamed') })}>
                  <Trash2 aria-hidden="true" />
                </Button>
              </li>
            ))}
          </ul>
        )}
        <form
          method="post"
          noValidate
          onSubmit={(e: FormEvent) => {
            e.preventDefault()
            add.mutate()
          }}
          className="grid items-start gap-x-4 md:grid-cols-2"
        >
          <Field label={t('passkey.name')} optional>
            {(p) => <TextInput {...p} value={name} maxLength={60} onChange={(e) => setName(e.target.value)} />}
          </Field>
          {user.has_password && (
            <Field label={t('auth.currentPasswordLabel')}>{(p) => <SecretInput {...p} autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} />}</Field>
          )}
          <div className="md:col-span-2">
            <FormError>{add.error && !isCancelled(add.error) ? errorMessage(t, add.error) : undefined}</FormError>
            <Button type="submit" busy={add.isPending} disabled={user.has_password && password === ''}>
              <Fingerprint aria-hidden="true" />
              {t('passkey.add')}
            </Button>
          </div>
        </form>
      </Card>
      <ConfirmDialog
        open={removing !== null}
        title={t('passkey.removeTitle')}
        description={t('passkey.removeBody')}
        confirmLabel={t('passkey.remove')}
        tone="danger"
        busy={remove.isPending}
        onCancel={() => {
          remove.reset()
          setRemoving(null)
        }}
        onConfirm={() => removing && remove.mutate(removing.id)}
      >
        {remove.error ? <FormError>{errorMessage(t, remove.error)}</FormError> : null}
      </ConfirmDialog>
    </section>
  )
}
