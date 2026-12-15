import { useState } from 'react'
import { useSearchParams } from 'react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Badge } from '../../components/Badge'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { ConfirmDialog } from '../../components/ConfirmDialog'
import { Field, inputClass, TextInput } from '../../components/Field'
import { FormError } from '../../components/FormError'
import { PageHeader } from '../../components/PageHeader'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { adminError, useTranslation } from './i18n'
import type { Member, Organization } from './types'
import { usePaged } from './usePaged'
import { BackLink, DataTable, PagedView, ReasonDialog } from './ui'

const ROLES = ['partner_admin', 'partner_staff', 'station_manager'] as const

function Members({ orgId }: { orgId: string }) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const toast = useToast()
  const paged = usePaged<Member>(`members-${orgId}`, `/admin/organizations/${encodeURIComponent(orgId)}/members`)
  const [open, setOpen] = useState(false)
  const [form, setForm] = useState({ email: '', full_name: '', role: 'partner_admin' as string })
  const [secret, setSecret] = useState<string | null>(null)
  const [copied, setCopied] = useState(false)
  const add = useMutation({
    mutationFn: (reason: string) => api.post<{ initial_password: string }>(`/admin/organizations/${encodeURIComponent(orgId)}/members`, { ...form, email: form.email.trim(), full_name: form.full_name.trim(), reason }),
    onSuccess: (res) => {
      setSecret(res.initial_password)
      setOpen(false)
      setForm({ email: '', full_name: '', role: 'partner_admin' })
      void qc.invalidateQueries({ queryKey: ['admin', `members-${orgId}`] })
    },
  })
  const formOk = /\S+@\S+\.\S+/.test(form.email) && form.full_name.trim() !== ''
  return (
    <>
      <BackLink to="/admin/organizations">{t('nav.organizations')}</BackLink>
      <PageHeader title={t('admin.org.members')} actions={<Button onClick={() => setOpen(true)}>{t('admin.org.addMember')}</Button>} />
      {secret && (
        <Card className="mb-4 border-warning-600">
          <p className="text-sm font-semibold text-navy-900">{t('admin.org.passwordOnce')}</p>
          <p className="mt-2 flex flex-wrap items-center gap-3">
            <code className="rounded bg-slate-100 px-2 py-1 text-sm">{secret}</code>
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                void navigator.clipboard?.writeText(secret)
                setCopied(true)
              }}
            >
              {copied ? t('admin.org.copied') : t('admin.org.copy')}
            </Button>
            <Button
              size="sm"
              variant="ghost"
              onClick={() => {
                setSecret(null)
                setCopied(false)
                toast.show({ message: t('admin.org.memberAdded'), tone: 'success' })
              }}
            >
              {t('common.dismiss')}
            </Button>
          </p>
        </Card>
      )}
      <PagedView paged={paged} empty={t('admin.org.noMembers')}>
        {(rows) => (
          <DataTable
            label={t('admin.org.members')}
            rows={rows}
            rowKey={(r) => r.id}
            columns={[
              { key: 'n', header: t('admin.col.name'), cell: (r) => r.full_name },
              { key: 'e', header: t('admin.col.email'), cell: (r) => r.email },
              { key: 'r', header: t('admin.col.role'), cell: (r) => t(`roles.${r.role}`, { defaultValue: r.role }) },
              { key: 's', header: t('admin.col.status'), cell: (r) => <Badge tone={r.suspended ? 'danger' : 'success'}>{r.suspended ? t('admin.customer.suspended') : t('admin.customer.active')}</Badge> },
            ]}
          />
        )}
      </PagedView>
      <ReasonDialog
        open={open}
        title={t('admin.org.addMember')}
        description={t('admin.org.addMemberDesc')}
        confirmLabel={t('admin.org.create')}
        busy={add.isPending}
        error={add.error}
        extraValid={formOk}
        extra={
          <>
            <Field label={t('admin.col.name')}>{(c) => <TextInput {...c} value={form.full_name} onChange={(e) => setForm({ ...form, full_name: e.target.value })} />}</Field>
            <Field label={t('admin.col.email')}>{(c) => <TextInput {...c} type="email" autoComplete="off" value={form.email} onChange={(e) => setForm({ ...form, email: e.target.value })} />}</Field>
            <Field label={t('admin.col.role')}>
              {(c) => (
                <select {...c} className={inputClass} value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value })}>
                  {ROLES.map((r) => (
                    <option key={r} value={r}>
                      {t(`roles.${r}`)}
                    </option>
                  ))}
                </select>
              )}
            </Field>
          </>
        }
        onCancel={() => {
          add.reset()
          setOpen(false)
        }}
        onConfirm={(reason) => add.mutate(reason)}
      />
    </>
  )
}

/** /admin/organizations: operators and partners, add one, and manage a partner's staff accounts. */
export default function Organizations() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const toast = useToast()
  const [params, setParams] = useSearchParams()
  const orgId = params.get('org')
  const paged = usePaged<Organization>('orgs', '/admin/organizations')
  const [open, setOpen] = useState(false)
  const [form, setForm] = useState({ name: '', kind: 'partner', city: '' })
  const create = useMutation({
    mutationFn: () => api.post('/admin/organizations', { name: form.name.trim(), kind: form.kind, ...(form.city.trim() ? { city: form.city.trim() } : {}) }),
    onSuccess: () => {
      toast.show({ message: t('admin.station.saved'), tone: 'success' })
      setOpen(false)
      setForm({ name: '', kind: 'partner', city: '' })
      void qc.invalidateQueries({ queryKey: ['admin', 'orgs'] })
    },
  })

  if (orgId) return <Members orgId={orgId} />

  return (
    <>
      <PageHeader title={t('nav.organizations')} actions={<Button onClick={() => setOpen(true)}>{t('admin.org.add')}</Button>} />
      <PagedView paged={paged} empty={t('admin.org.empty')}>
        {(rows) => (
          <DataTable
            label={t('nav.organizations')}
            rows={rows}
            rowKey={(r) => r.id}
            columns={[
              { key: 'n', header: t('admin.col.name'), cell: (r) => <span className="font-semibold text-navy-900">{r.name}</span> },
              { key: 'k', header: t('admin.org.kind'), cell: (r) => t(`admin.org.kinds.${r.kind}`, { defaultValue: r.kind }) },
              { key: 'c', header: t('admin.org.city'), cell: (r) => r.city ?? '—' },
              { key: 's', header: t('admin.col.status'), cell: (r) => <Badge tone={r.enabled ? 'success' : 'neutral'}>{r.enabled ? t('admin.station.enabled') : t('admin.station.disabled')}</Badge> },
              {
                key: 'a',
                header: t('admin.col.actions'),
                cell: (r) =>
                  r.kind === 'partner' ? (
                    <Button size="sm" variant="outline" onClick={() => setParams({ org: r.id })}>
                      {t('admin.org.members')}
                    </Button>
                  ) : null,
              },
            ]}
          />
        )}
      </PagedView>
      <ConfirmDialog
        open={open}
        title={t('admin.org.add')}
        confirmLabel={t('admin.org.create')}
        busy={create.isPending}
        confirmDisabled={form.name.trim() === ''}
        onCancel={() => {
          create.reset()
          setOpen(false)
        }}
        onConfirm={() => create.mutate()}
      >
        <Field label={t('admin.col.name')}>{(c) => <TextInput {...c} value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} />}</Field>
        <Field label={t('admin.org.kind')}>
          {(c) => (
            <select {...c} className={inputClass} value={form.kind} onChange={(e) => setForm({ ...form, kind: e.target.value })}>
              <option value="partner">{t('admin.org.kinds.partner')}</option>
              <option value="operator">{t('admin.org.kinds.operator')}</option>
            </select>
          )}
        </Field>
        <Field label={t('admin.org.city')} optional>
          {(c) => <TextInput {...c} value={form.city} onChange={(e) => setForm({ ...form, city: e.target.value })} />}
        </Field>
        <FormError>{create.error ? adminError(t, create.error) : undefined}</FormError>
      </ConfirmDialog>
    </>
  )
}
