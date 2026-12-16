import { useState } from 'react'
import { useSearchParams } from 'react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Ban, Building2, FileText, Handshake, KeyRound, Pencil, Undo2, UserPlus, Users } from 'lucide-react'
import { useAuth } from '../../app/auth.store'
import { Avatar } from '../../components/Avatar'
import { Badge } from '../../components/Badge'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { ConfirmDialog } from '../../components/ConfirmDialog'
import { Field, inputClass, TextInput } from '../../components/Field'
import { FormError } from '../../components/FormError'
import { PageHeader } from '../../components/PageHeader'
import { Reveal } from '../../components/Reveal'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { cn } from '../../lib/cn'
import { Agreements } from './Agreements'
import { adminError, useTranslation } from './i18n'
import { EditOrganizationDialog } from './OrganizationForm'
import { SecretCard } from './SecretCard'
import type { Member, Organization } from './types'
import { usePaged } from './usePaged'
import { BackLink, DataTable, PagedView, ReasonDialog } from './ui'

const ROLES = ['partner_admin', 'partner_staff', 'station_manager'] as const

function Members({ orgId }: { orgId: string }) {
  const { t } = useTranslation()
  const ownId = useAuth((s) => s.user?.id)
  const qc = useQueryClient()
  const toast = useToast()
  const paged = usePaged<Member>(`members-${orgId}`, `/admin/organizations/${encodeURIComponent(orgId)}/members`)
  const [open, setOpen] = useState(false)
  const [form, setForm] = useState({ email: '', full_name: '', role: 'partner_admin' as string })
  const [secret, setSecret] = useState<{ label: string; value: string } | null>(null)
  const add = useMutation({
    gcTime: 0, // the answer holds a password: do not keep it
    mutationFn: (reason: string) => api.post<{ initial_password: string }>(`/admin/organizations/${encodeURIComponent(orgId)}/members`, { ...form, email: form.email.trim(), full_name: form.full_name.trim(), reason }),
    onSuccess: (res) => {
      setSecret({ label: t('admin.org.passwordOnce'), value: res.initial_password })
      setOpen(false)
      setForm({ email: '', full_name: '', role: 'partner_admin' })
      void qc.invalidateQueries({ queryKey: ['admin', `members-${orgId}`] })
    },
  })
  const [target, setTarget] = useState<Member | null>(null)
  const toggle = useMutation({
    mutationFn: ({ m, reason }: { m: Member; reason: string }) => api.post(`/admin/users/${encodeURIComponent(m.id)}/${m.suspended ? 'unsuspend' : 'suspend'}`, { reason }),
    onSuccess: () => {
      toast.show({ message: t('admin.customer.done'), tone: 'success' })
      setTarget(null)
      void qc.invalidateQueries({ queryKey: ['admin', `members-${orgId}`] })
    },
  })
  const [resetting, setResetting] = useState<Member | null>(null)
  const reset = useMutation({
    gcTime: 0, // the answer holds a password: do not keep it
    mutationFn: ({ m, reason }: { m: Member; reason: string }) => api.post<{ temporary_password: string }>(`/admin/users/${encodeURIComponent(m.id)}/password/reset`, { reason }),
    onSuccess: (res, { m }) => {
      setSecret({ label: t('admin.org.resetOnce', { name: m.full_name }), value: res.temporary_password })
      setResetting(null)
    },
  })
  const formOk = /\S+@\S+\.\S+/.test(form.email) && form.full_name.trim() !== ''
  return (
    <>
      <BackLink to="/admin/organizations">{t('nav.organizations')}</BackLink>
      <PageHeader title={t('admin.org.members')} actions={<Button onClick={() => setOpen(true)}>
            <UserPlus aria-hidden="true" />
            {t('admin.org.addMember')}
          </Button>} />
      {secret && (
        <SecretCard
          label={secret.label}
          secret={secret.value}
          onDone={() => {
            setSecret(null)
            // The mutations hold the same password until they are reset.
            add.reset()
            reset.reset()
          }}
        />
      )}
      <PagedView paged={paged} empty={t('admin.org.noMembers')}>
        {(rows) => (
          <DataTable
            label={t('admin.org.members')}
            rows={rows}
            rowKey={(r) => r.id}
            columns={[
              { key: 'n', header: t('admin.col.name'), cell: (r) => <span className="inline-flex items-center gap-3 font-semibold text-navy-900"><Avatar name={r.full_name} />{r.full_name}</span> },
              { key: 'e', header: t('admin.col.email'), cell: (r) => r.email },
              { key: 'r', header: t('admin.col.role'), cell: (r) => t(`roles.${r.role}`, { defaultValue: r.role }) },
              { key: 's', header: t('admin.col.status'), cell: (r) => <Badge tone={r.suspended ? 'danger' : 'success'}>{r.suspended ? t('admin.customer.suspended') : t('admin.customer.active')}</Badge> },
              {
                key: 'a',
                header: t('admin.col.actions'),
                cell: (r) => (
                  <div className="flex flex-wrap gap-2">
                    <Button size="sm" variant="outline" onClick={() => setTarget(r)}>
                      {r.suspended ? <Undo2 aria-hidden="true" /> : <Ban aria-hidden="true" />}
                      {r.suspended ? t('admin.customer.unsuspend') : t('admin.customer.suspend')}
                    </Button>
                    {/* One's own password is changed from the account menu. */}
                    {r.id !== ownId && (
                      <Button size="sm" variant="outline" onClick={() => setResetting(r)}>
                        <KeyRound aria-hidden="true" />
                        {t('admin.customer.resetPassword')}
                      </Button>
                    )}
                  </div>
                ),
              },
            ]}
          />
        )}
      </PagedView>
      <ReasonDialog
        open={target !== null}
        title={t(target?.suspended ? 'admin.org.unsuspendTitle' : 'admin.org.suspendTitle', { name: target?.full_name ?? '' })}
        description={t(target?.suspended ? 'admin.org.unsuspendDesc' : 'admin.org.suspendDesc')}
        confirmLabel={target?.suspended ? t('admin.customer.unsuspend') : t('admin.customer.suspend')}
        tone={target?.suspended ? 'primary' : 'danger'}
        busy={toggle.isPending}
        error={toggle.error}
        onCancel={() => {
          toggle.reset()
          setTarget(null)
        }}
        onConfirm={(reason) => target && toggle.mutate({ m: target, reason })}
      />
      <ReasonDialog
        open={resetting !== null}
        title={t('admin.org.resetTitle', { name: resetting?.full_name ?? '' })}
        description={t('admin.org.resetDesc')}
        confirmLabel={t('admin.customer.resetPassword')}
        busy={reset.isPending}
        error={reset.error}
        onCancel={() => {
          reset.reset()
          setResetting(null)
        }}
        onConfirm={(reason) => resetting && reset.mutate({ m: resetting, reason })}
      />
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

/** /admin/organizations: operators and partners, add one, and manage a partner's agreements and staff accounts. */
export default function Organizations() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const toast = useToast()
  const canOrgs = useAuth((s) => s.user?.permissions.includes('orgs:write') ?? false)
  const [params, setParams] = useSearchParams()
  const orgId = params.get('org')
  const paged = usePaged<Organization>('orgs', '/admin/organizations')
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState<Organization | null>(null)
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

  if (orgId) return params.get('view') === 'agreements' || !canOrgs ? <Agreements orgId={orgId} /> : <Members orgId={orgId} />

  return (
    <>
      <PageHeader title={t('nav.organizations')} actions={canOrgs ? <Button onClick={() => setOpen(true)}><Building2 aria-hidden="true" />{t('admin.org.add')}</Button> : undefined} />
      <PagedView paged={paged} empty={t('admin.org.empty')}>
        {(rows) => (
          <ul aria-label={t('nav.organizations')} className="grid gap-4 md:grid-cols-2 xl:grid-cols-3 xl:gap-5">
            {rows.map((r, i) => (
              <Reveal as="li" key={r.id} delay={(i % 3) * 70}>
                <Card lift className="flex h-full flex-col">
                  <div className="flex items-start justify-between gap-3">
                    <span aria-hidden="true" className={cn('inline-flex size-14 items-center justify-center rounded-full text-navy-900', r.kind === 'operator' ? 'bg-sky' : 'bg-lilac')}>
                      {r.kind === 'operator' ? <Building2 className="size-6" /> : <Handshake className="size-6" />}
                    </span>
                    <Badge tone={r.enabled ? 'success' : 'neutral'}>{r.enabled ? t('admin.station.enabled') : t('admin.station.disabled')}</Badge>
                  </div>
                  <h2 className="mt-4 text-xl font-semibold tracking-tight text-navy-900">{r.name}</h2>
                  <p className="mt-0.5 text-sm text-slate-600">{[t(`admin.org.kinds.${r.kind}`, { defaultValue: r.kind }), r.city].filter(Boolean).join(' · ')}</p>
                  {(canOrgs || r.kind === 'partner') && (
                    <div className="mt-auto flex flex-wrap gap-2 pt-6">
                      {canOrgs && (
                        <Button size="sm" variant="outline" onClick={() => setEditing(r)}>
                          <Pencil aria-hidden="true" />
                          {t('admin.org.edit')}
                        </Button>
                      )}
                      {r.kind === 'partner' && (
                        <>
                      <Button size="sm" variant="secondary" onClick={() => setParams({ org: r.id, view: 'agreements' })}>
                        <FileText aria-hidden="true" />
                        {t('admin.agreement.open')}
                      </Button>
                      {canOrgs && (
                        <Button size="sm" variant="outline" onClick={() => setParams({ org: r.id })}>
                          <Users aria-hidden="true" />
                          {t('admin.org.members')}
                        </Button>
                      )}
                        </>
                      )}
                    </div>
                  )}
                </Card>
              </Reveal>
            ))}
          </ul>
        )}
      </PagedView>
      {editing && <EditOrganizationDialog key={editing.id} organization={editing} onClose={() => setEditing(null)} />}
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
