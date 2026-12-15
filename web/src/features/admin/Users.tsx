import { useState } from 'react'
import { useSearchParams } from 'react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Ban, Building2, Clock, Headset, MapPinned, Search, ShieldCheck, ShieldUser, UserCog, UserPlus, UserRound, UserRoundCheck, Wrench } from 'lucide-react'
import { useAuth } from '../../app/auth.store'
import { Avatar } from '../../components/Avatar'
import { Badge } from '../../components/Badge'
import { Button, focusRing } from '../../components/Button'
import { Card, SectionHeader } from '../../components/Card'
import { CountUp } from '../../components/CountUp'
import { Donut } from '../../components/Donut'
import { PageHeader } from '../../components/PageHeader'
import { Reveal } from '../../components/Reveal'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { cn } from '../../lib/cn'
import { formatDateTime } from '../../lib/format'
import { SelectField, TextField } from './fields'
import { useTranslation } from './i18n'
import { SecretCard } from './SecretCard'
import type { Organization, StaffRole, StaffSummary, StaffUser } from './types'
import { getAll, usePaged } from './usePaged'
import { Filters, PagedView, ReasonDialog } from './ui'

const TEAM = ['super_admin', 'enebula_admin', 'operations_manager', 'support_agent'] as const
/** These belong to an organization and see only its stations. */
const SITE = ['station_manager', 'partner_admin', 'partner_staff'] as const

const ROLE_LOOK: Record<StaffRole, { icon: typeof UserCog; tint: string; color: string }> = {
  super_admin: { icon: ShieldCheck, tint: 'bg-mint', color: '#4ade80' },
  enebula_admin: { icon: ShieldUser, tint: 'bg-sky', color: '#7dd3fc' },
  operations_manager: { icon: Wrench, tint: 'bg-butter', color: '#fde68a' },
  support_agent: { icon: Headset, tint: 'bg-lilac', color: '#d8b4fe' },
  station_manager: { icon: MapPinned, tint: 'bg-butter', color: '#fdba74' },
  partner_admin: { icon: Building2, tint: 'bg-lilac', color: '#f9a8d4' },
  partner_staff: { icon: UserRound, tint: 'bg-sky', color: '#94a3b8' },
}

const isRole = (r: string | null): r is StaffRole => r !== null && r in ROLE_LOOK
const isSite = (r: StaffRole) => (SITE as readonly string[]).includes(r)

/** A role to pick, with what it lets the person do under it. */
function RoleField({ value, onChange, groups }: { value: StaffRole; onChange: (r: StaffRole) => void; groups: { label: string; roles: readonly StaffRole[] }[] }) {
  const { t } = useTranslation()
  return (
    <SelectField label={t('admin.col.role')} hint={t(`admin.users.can.${value}`)} value={value} onChange={(v) => onChange(v as StaffRole)}>
      {groups.map((g) => (
        <optgroup key={g.label} label={g.label}>
          {g.roles.map((r) => (
            <option key={r} value={r}>
              {t(`roles.${r}`)}
            </option>
          ))}
        </optgroup>
      ))}
    </SelectField>
  )
}

function Overview({ summary, role, onRole }: { summary: StaffSummary; role: StaffRole | null; onRole: (r: StaffRole | null) => void }) {
  const { t } = useTranslation()
  const facts = [
    { icon: UserRoundCheck, label: t('admin.users.active'), n: summary.total - summary.suspended },
    { icon: Clock, label: t('admin.users.waiting'), n: summary.waiting_first_sign_in },
    { icon: Ban, label: t('admin.users.suspended'), n: summary.suspended },
  ]
  return (
    <div className="mb-4 grid gap-4 lg:grid-cols-12 xl:mb-5 xl:gap-5">
      <Reveal className="lg:col-span-4">
        <section aria-label={t('admin.users.total')} className="brand-panel flex h-full flex-col justify-between gap-6 overflow-hidden rounded-tile p-6 text-white">
          <Donut className="m-auto w-44" parts={[...TEAM, ...SITE].map((r) => ({ value: summary.by_role[r] ?? 0, color: ROLE_LOOK[r].color }))}>
            <p className="tabular font-display text-4xl font-semibold">
              <CountUp value={summary.total} format={(n) => String(Math.round(n))} />
            </p>
            <p className="mx-auto max-w-24 text-xs leading-4 text-slate-300">{t('admin.users.total')}</p>
          </Donut>
          <dl className="divide-y divide-white/10 text-sm">
            {facts.map((f) => (
              <div key={f.label} className="flex items-center justify-between gap-4 py-2.5">
                <dt className="flex items-center gap-2.5 text-slate-200">
                  <f.icon aria-hidden="true" className="size-4 shrink-0" />
                  {f.label}
                </dt>
                <dd className="tabular font-display text-lg font-semibold">{f.n}</dd>
              </div>
            ))}
          </dl>
        </section>
      </Reveal>
      <Reveal delay={80} className="lg:col-span-8">
        <Card className="flex h-full flex-col gap-5">
          {[
            { label: t('admin.users.team'), roles: TEAM },
            { label: t('admin.users.site'), roles: SITE },
          ].map((g) => (
            <div key={g.label} role="group" aria-label={g.label} className="flex-1">
              <h2 className="mb-2.5 text-sm font-medium text-slate-600">{g.label}</h2>
              <div className={cn('grid gap-2.5 sm:grid-cols-2', g.roles.length === 3 && 'xl:grid-cols-3')}>
                {g.roles.map((r) => {
                  const { icon: Icon, tint } = ROLE_LOOK[r]
                  const on = role === r
                  return (
                    <button
                      key={r}
                      type="button"
                      aria-pressed={on}
                      onClick={() => onRole(on ? null : r)}
                      className={cn('flex items-start gap-3 rounded-2xl p-3 text-left max-sm:items-center transition-colors', on ? 'bg-navy-900 text-white' : 'bg-canvas text-navy-900 hover:bg-mint/60', focusRing)}
                    >
                      <span aria-hidden="true" className={cn('inline-flex size-10 shrink-0 items-center justify-center rounded-full text-navy-900', tint)}>
                        <Icon className="size-5" />
                      </span>
                      <span className="min-w-0 flex-1">
                        <span className="flex items-baseline justify-between gap-2 font-semibold">
                          {t(`roles.${r}`)}
                          <span className="tabular font-display text-lg leading-none">{summary.by_role[r] ?? 0}</span>
                        </span>
                        <span className={cn('mt-0.5 block text-xs leading-5 max-sm:hidden', on ? 'text-slate-200' : 'text-slate-600')}>{t(`admin.users.can.${r}`)}</span>
                      </span>
                    </button>
                  )
                })}
              </div>
            </div>
          ))}
        </Card>
      </Reveal>
    </div>
  )
}

type Action = { kind: 'role' | 'reset' | 'toggle'; user: StaffUser }
const EMPTY = { full_name: '', email: '', role: 'support_agent' as StaffRole, organization_id: '' }

/** /admin/users: every staff account (Enebula's team and the staff of organizations): add one, change its role, reset its password, suspend it. */
export default function Users() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const me = useAuth((s) => s.user)
  const iAmSuper = me?.role === 'super_admin'
  const qc = useQueryClient()
  const toast = useToast()
  const [params, setParams] = useSearchParams()
  const role = isRole(params.get('role')) ? (params.get('role') as StaffRole) : null
  const status = ['active', 'suspended'].includes(params.get('status') ?? '') ? params.get('status')! : ''
  const setFilter = (k: string, v: string | null) =>
    setParams(
      (p) => {
        if (v) p.set(k, v)
        else p.delete(k)
        return p
      },
      { replace: true },
    )
  // Names stay out of the address.
  const [text, setText] = useState('')
  const [term, setTerm] = useState('')

  const summary = useQuery({ queryKey: ['admin', 'users-summary'], queryFn: ({ signal }) => api.get<StaffSummary>('/admin/users/summary', { signal }) })
  const paged = usePaged<StaffUser>('users', '/admin/users', { q: term || undefined, role: role ?? undefined, status: status || undefined })
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ['admin', 'users'] })
    void qc.invalidateQueries({ queryKey: ['admin', 'users-summary'] })
  }

  const [secret, setSecret] = useState<{ label: string; value: string } | null>(null)
  const showSecret = (label: string, value: string) => {
    setSecret({ label, value })
    window.scrollTo({ top: 0 }) // the card is above the list
  }

  const [adding, setAdding] = useState(false)
  const [form, setForm] = useState(EMPTY)
  const orgs = useQuery({ queryKey: ['admin', 'orgs-all'], enabled: adding && isSite(form.role), queryFn: ({ signal }) => getAll<Organization>('/admin/organizations', {}, signal) })
  const add = useMutation({
    gcTime: 0, // the answer holds a password: do not keep it
    mutationFn: (reason: string) =>
      api.post<{ initial_password: string }>('/admin/users', {
        full_name: form.full_name.trim(),
        email: form.email.trim(),
        role: form.role,
        ...(isSite(form.role) ? { organization_id: form.organization_id } : {}),
        reason,
      }),
    onSuccess: (res) => {
      showSecret(t('admin.users.passwordOnce', { name: form.full_name.trim() }), res.initial_password)
      setAdding(false)
      setForm(EMPTY)
      refresh()
    },
  })
  const formOk = form.full_name.trim() !== '' && /\S+@\S+\.\S+/.test(form.email) && (!isSite(form.role) || form.organization_id !== '')

  const [action, setAction] = useState<Action | null>(null)
  const [newRole, setNewRole] = useState<StaffRole>('support_agent')
  const act = useMutation({
    gcTime: 0, // a reset's answer holds a password: do not keep it
    mutationFn: async ({ a, reason }: { a: Action; reason: string }) => {
      const base = `/admin/users/${encodeURIComponent(a.user.id)}`
      if (a.kind === 'role') await api.patch(`${base}/role`, { role: newRole, reason })
      else if (a.kind === 'toggle') await api.post(`${base}/${a.user.suspended ? 'unsuspend' : 'suspend'}`, { reason })
      else return (await api.post<{ temporary_password: string }>(`${base}/password/reset`, { reason })).temporary_password
      return null
    },
    onSuccess: (password, { a }) => {
      if (password) showSecret(t('admin.org.resetOnce', { name: nameOf(a.user) }), password)
      else toast.show({ message: t('admin.customer.done'), tone: 'success' })
      setAction(null)
      refresh()
    },
  })
  const nameOf = (u: StaffUser) => u.full_name || u.email || ''
  const suspended = action?.user.suspended ?? false
  const dialog = {
    role: { title: 'admin.users.roleTitle', desc: 'admin.users.roleDesc', confirm: t('admin.users.changeRole') },
    reset: { title: 'admin.org.resetTitle', desc: 'admin.org.resetDesc', confirm: t('admin.customer.resetPassword') },
    toggle: suspended
      ? { title: 'admin.org.unsuspendTitle', desc: 'admin.org.unsuspendDesc', confirm: t('admin.customer.unsuspend') }
      : { title: 'admin.org.suspendTitle', desc: 'admin.org.suspendDesc', confirm: t('admin.customer.suspend') },
  }[action?.kind ?? 'role']

  const team = { label: t('admin.users.team'), roles: iAmSuper ? TEAM : TEAM.filter((r) => r !== 'super_admin') }
  const site = { label: t('admin.users.site'), roles: SITE }

  return (
    <>
      <PageHeader
        title={t('admin.users.title')}
        subtitle={t('admin.users.subtitle')}
        actions={
          <Button onClick={() => setAdding(true)}>
            <UserPlus aria-hidden="true" />
            {t('admin.users.add')}
          </Button>
        }
      />
      {secret && (
        <SecretCard
          label={secret.label}
          secret={secret.value}
          onDone={() => {
            setSecret(null)
            // The mutations hold the same password until they are reset.
            add.reset()
            act.reset()
          }}
        />
      )}
      {summary.data && <Overview summary={summary.data} role={role} onRole={(r) => setFilter('role', r)} />}

      <SectionHeader count={paged.query.isSuccess ? paged.total : undefined} aside={role && <Button size="sm" variant="outline" onClick={() => setFilter('role', null)}>{t('admin.users.allRoles')}</Button>}>
        {role ? t(`roles.${role}`) : t('admin.users.everyone')}
      </SectionHeader>
      <form
        role="search"
        onSubmit={(e) => {
          e.preventDefault()
          setTerm(text.trim())
        }}
      >
        <Filters className="xl:grid-cols-2">
          <div className="flex items-start gap-3">
            <div className="min-w-0 flex-1">
              <TextField label={t('admin.users.search')} type="search" value={text} onChange={(v) => (setText(v), v === '' && setTerm(''))} />
            </div>
            {/* Level with the field, below its label. */}
            <Button type="submit" className="mt-6">
              <Search aria-hidden="true" />
              {t('admin.search')}
            </Button>
          </div>
          <SelectField label={t('admin.col.status')} value={status} onChange={(v) => setFilter('status', v)}>
            <option value="">{t('admin.users.anyStatus')}</option>
            <option value="active">{t('admin.customer.active')}</option>
            <option value="suspended">{t('admin.customer.suspended')}</option>
          </SelectField>
        </Filters>
      </form>

      <PagedView paged={paged} empty={t('admin.users.empty')}>
        {(rows) => (
          <ul aria-label={t('admin.users.title')} className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3 xl:gap-5">
            {rows.map((u, i) => {
              const own = u.id === me?.id
              const locked = u.role === 'super_admin' && !iAmSuper
              return (
                <Reveal as="li" key={u.id} delay={(i % 3) * 70}>
                  <Card lift className="flex h-full flex-col">
                    <div className="flex items-center gap-3">
                      <Avatar name={nameOf(u)} />
                      <div className="min-w-0 flex-1">
                        <h3 className="truncate text-lg font-semibold tracking-tight text-navy-900">{nameOf(u)}</h3>
                        {u.full_name && <p title={u.email ?? undefined} className="truncate text-sm text-slate-600">{u.email}</p>}
                      </div>
                      <Badge tone={u.suspended ? 'danger' : 'success'} className="shrink-0 self-start">
                        {u.suspended ? t('admin.customer.suspended') : t('admin.customer.active')}
                      </Badge>
                    </div>
                    <dl className="mt-4 space-y-1.5 rounded-2xl bg-canvas px-4 py-3 text-sm">
                      {[
                        [t('admin.col.role'), t(`roles.${u.role}`)],
                        [t('admin.users.belongs'), u.organization_name ?? 'Enebula'],
                        [t('admin.customer.lastLogin'), u.last_login_at ? formatDateTime(u.last_login_at, lng) : t('admin.users.never')],
                      ].map(([k, v]) => (
                        <div key={k} className="flex items-baseline justify-between gap-4">
                          <dt className="text-slate-600">{k}</dt>
                          <dd className="text-right font-semibold text-navy-900">{v}</dd>
                        </div>
                      ))}
                    </dl>
                    {u.must_change_password && !u.suspended && <p className="mt-3 text-xs text-slate-600">{t('admin.users.temporary')}</p>}
                    {own || locked ? (
                      <p className="mt-auto pt-4 text-sm text-slate-600">{own ? t('admin.users.you') : t('admin.users.superOnly')}</p>
                    ) : (
                      <div role="group" aria-label={nameOf(u)} className="mt-auto flex flex-wrap gap-2 pt-5">
                        <Button
                          size="sm"
                          variant="secondary"
                          aria-label={t('admin.users.changeRole')}
                          onClick={() => {
                            setNewRole(u.role)
                            setAction({ kind: 'role', user: u })
                          }}
                        >
                          {t('admin.col.role')}
                        </Button>
                        {!u.password_managed && (
                          <Button size="sm" variant="outline" aria-label={t('admin.customer.resetPassword')} onClick={() => setAction({ kind: 'reset', user: u })}>
                            {t('admin.users.password')}
                          </Button>
                        )}
                        <Button size="sm" variant="outline" onClick={() => setAction({ kind: 'toggle', user: u })}>
                          {u.suspended ? t('admin.customer.unsuspend') : t('admin.customer.suspend')}
                        </Button>
                      </div>
                    )}
                  </Card>
                </Reveal>
              )
            })}
          </ul>
        )}
      </PagedView>

      <ReasonDialog
        open={action !== null}
        title={t(dialog.title, { name: action ? nameOf(action.user) : '' })}
        description={t(dialog.desc)}
        confirmLabel={dialog.confirm}
        tone={action?.kind === 'toggle' && !suspended ? 'danger' : 'primary'}
        busy={act.isPending}
        error={act.error}
        extraValid={action?.kind !== 'role' || newRole !== action.user.role}
        // A person stays on their side: an Enebula role has no organization, and a station role needs one.
        extra={action?.kind === 'role' ? <RoleField value={newRole} onChange={setNewRole} groups={[isSite(action.user.role) ? site : team]} /> : undefined}
        onCancel={() => {
          act.reset()
          setAction(null)
        }}
        onConfirm={(reason) => action && act.mutate({ a: action, reason })}
      />
      <ReasonDialog
        open={adding}
        title={t('admin.users.add')}
        description={t('admin.users.addDesc')}
        confirmLabel={t('admin.org.create')}
        busy={add.isPending}
        error={add.error ?? orgs.error}
        extraValid={formOk}
        extra={
          <>
            <TextField label={t('admin.col.name')} value={form.full_name} onChange={(v) => setForm({ ...form, full_name: v })} />
            <TextField label={t('admin.col.email')} type="email" value={form.email} onChange={(v) => setForm({ ...form, email: v })} />
            <RoleField value={form.role} onChange={(r) => setForm({ ...form, role: r })} groups={[team, site]} />
            {isSite(form.role) && (
              <SelectField label={t('admin.users.organization')} value={form.organization_id} onChange={(v) => setForm({ ...form, organization_id: v })}>
                <option value="">{orgs.isPending ? t('common.loading') : t('admin.choose')}</option>
                {(orgs.data ?? []).map((o) => (
                  <option key={o.id} value={o.id}>
                    {o.name}
                  </option>
                ))}
              </SelectField>
            )}
          </>
        }
        onCancel={() => {
          add.reset()
          setAdding(false)
        }}
        onConfirm={(reason) => add.mutate(reason)}
      />
    </>
  )
}
