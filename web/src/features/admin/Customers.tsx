import { useRef, useState } from 'react'
import { useLocation, useNavigate, useSearchParams } from 'react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Ban, KeyRound, RotateCcw, Scale, Search, Undo2 } from 'lucide-react'
import { useAuth } from '../../app/auth.store'
import { Avatar } from '../../components/Avatar'
import { Badge } from '../../components/Badge'
import { Button, focusRing } from '../../components/Button'
import { Cable } from '../../components/Cable'
import { Card, SectionHeader } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { Field, TextInput } from '../../components/Field'
import { Kpi } from '../../components/Kpi'
import { PageHeader } from '../../components/PageHeader'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { cn } from '../../lib/cn'
import { formatDateTime, formatRwf, formatRwfParts, formatSignedRwf } from '../../lib/format'
import { IntentKey, isDefinitiveRefusal } from '../customer/idempotency'
import { SessionLink } from './RecentSessions'
import { adminError, useTranslation } from './i18n'
import { SecretCard } from './SecretCard'
import type { CustomerDetail, CustomerRow } from './types'
import { withQuery } from './usePaged'
import { BackLink, DataTable, ReasonDialog, Row, TableSkeleton } from './ui'

type Dialog = 'adjust' | 'suspend' | 'unsuspend' | 'pin' | 'password' | null

function CustomerPanel({ id }: { id: string }) {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const qc = useQueryClient()
  const toast = useToast()
  const canAdjust = useAuth((s) => s.user?.permissions.includes('wallet:adjust') ?? false)
  const q = useQuery({ queryKey: ['admin', 'customer', id], queryFn: ({ signal }) => api.get<CustomerDetail>(`/admin/customers/${encodeURIComponent(id)}`, { signal }) })
  const [dialog, setDialog] = useState<Dialog>(null)
  const [amount, setAmount] = useState('')
  const intent = useRef(new IntentKey())
  // The temporary password of a reset: only here, until "I have saved it" or leaving the page.
  const [secret, setSecret] = useState<string | null>(null)

  const parsed = /^-?\d+$/.test(amount.trim()) ? Number(amount.trim()) : NaN
  const amountOk = Number.isSafeInteger(parsed) && parsed !== 0

  const act = useMutation({
    gcTime: 0, // a reset's answer holds a password: do not keep it
    mutationFn: async ({ kind, reason }: { kind: Exclude<Dialog, null>; reason: string }) => {
      const base = `/admin/customers/${encodeURIComponent(id)}`
      if (kind === 'adjust') {
        // One Idempotency-Key per intent: a retry after an unknown outcome reuses it.
        const key = intent.current.get(`${parsed}|${reason}`)
        try {
          const res = await api.post(`${base}/wallet/adjust`, { amount: parsed, reason }, { idempotencyKey: key })
          intent.current.settle()
          return res
        } catch (e) {
          if (isDefinitiveRefusal(e)) intent.current.settle()
          throw e
        }
      }
      if (kind === 'password') {
        setSecret((await api.post<{ temporary_password: string }>(`${base}/password/reset`, { reason })).temporary_password)
        return
      }
      if (kind === 'pin') return api.post(`${base}/pin/reset`, { reason })
      return api.post(`${base}/${kind}`, { reason })
    },
    onSuccess: () => {
      toast.show({ message: t('admin.customer.done'), tone: 'success' })
      setDialog(null)
      setAmount('')
      void qc.invalidateQueries({ queryKey: ['admin'] })
    },
  })

  if (q.isPending) return <TableSkeleton />
  if (q.isError) return <ErrorState title={t('admin.loadFailed')} message={adminError(t, q.error)} onRetry={() => void q.refetch()} />
  const { customer: c, wallet } = q.data
  const close = () => {
    act.reset()
    setDialog(null)
  }

  return (
    <>
      <PageHeader
        title={c.full_name || c.phone}
        subtitle={c.phone}
        actions={
          canAdjust ? (
            <>
              <Button variant="outline" onClick={() => setDialog('adjust')}>
                <Scale aria-hidden="true" />
                {t('admin.customer.adjust')}
              </Button>
              <Button variant="outline" onClick={() => setDialog(c.suspended ? 'unsuspend' : 'suspend')}>
                {c.suspended ? <Undo2 aria-hidden="true" /> : <Ban aria-hidden="true" />}
                {c.suspended ? t('admin.customer.unsuspend') : t('admin.customer.suspend')}
              </Button>
              <Button variant="outline" onClick={() => setDialog('pin')}>
                <RotateCcw aria-hidden="true" />
                {t('admin.customer.resetPin')}
              </Button>
              <Button variant="outline" onClick={() => setDialog('password')}>
                <KeyRound aria-hidden="true" />
                {t('admin.customer.resetPassword')}
              </Button>
            </>
          ) : undefined
        }
      />
      {secret && <SecretCard label={t('admin.customer.passwordOnce')} secret={secret} onDone={() => setSecret(null)} />}
      <div className="grid items-start gap-4 xl:grid-cols-12 xl:gap-5">
      <div className="space-y-4 xl:sticky xl:top-24 xl:col-span-4 xl:space-y-5">
      <section className="brand-panel relative animate-rise overflow-hidden rounded-tile p-6 text-white">
        <Cable flowing={false} className="pointer-events-none absolute -top-3 -right-20 w-72 opacity-50" />
        <Kpi inverse big className="relative" label={t('admin.customer.balance')} value={wallet ? formatRwfParts(wallet.balance_rwf, lng).value : '—'} unit={wallet ? 'RWF' : undefined} />
        {wallet && (
          <dl className="relative mt-5 grid grid-cols-2 gap-4 border-t border-white/15 pt-4">
            {(
              [
                [t('admin.customer.available'), wallet.available_rwf],
                [t('admin.customer.held'), wallet.held_rwf],
              ] as const
            ).map(([k, v]) => (
              <div key={k}>
                <dt className="text-sm text-slate-200">{k}</dt>
                <dd className="tabular font-display text-xl font-semibold">{formatRwf(v, lng)}</dd>
              </div>
            ))}
          </dl>
        )}
      </section>
      <Card>
        <h2 className="mb-2 text-xl font-semibold tracking-tight text-navy-900">{t('admin.customer.profile')}</h2>
        <dl className="divide-y divide-slate-200/60">
          <Row label={t('admin.col.status')}>{c.suspended ? <Badge tone="danger">{t('admin.customer.suspended')}</Badge> : <Badge tone="success">{t('admin.customer.active')}</Badge>}</Row>
          <Row label={t('admin.customer.pin')}>{c.pin.locked ? t('admin.customer.pinLocked') : c.pin.has_pin ? t('admin.customer.pinSet') : t('admin.customer.pinNone')}</Row>
          <Row label={t('admin.customer.password')}>{c.must_change_password ? t('admin.customer.passwordTemp') : c.has_password ? t('admin.customer.pinSet') : t('admin.customer.pinNone')}</Row>
          <Row label={t('admin.customer.phoneVerified')}>{c.phone_verified_at ? t('admin.customer.verified') : t('admin.customer.notVerified')}</Row>
          {c.sign_in_locked_until && <Row label={t('admin.customer.signInLocked')}>{formatDateTime(c.sign_in_locked_until, lng)}</Row>}
          <Row label={t('admin.customer.lastLogin')}>{formatDateTime(c.last_login_at, lng) || '—'}</Row>
        </dl>
      </Card>
      </div>

      <div className="min-w-0 xl:col-span-8">
      <SectionHeader>{t('admin.customer.ledger')}</SectionHeader>
      {q.data.ledger.length === 0 ? (
        <EmptyState title={t('admin.customer.noLedger')} />
      ) : (
        <DataTable
          label={t('admin.customer.ledger')}
          rows={q.data.ledger}
          rowKey={(r) => String(r.id)}
          columns={[
            { key: 'when', header: t('admin.col.when'), cell: (r) => <span className="tabular text-xs">{formatDateTime(r.created_at, lng)}</span> },
            { key: 'type', header: t('admin.col.type'), cell: (r) => t(`admin.ledger.${r.type}`, { defaultValue: r.type }) },
            { key: 'amt', header: t('admin.col.amount'), className: 'text-right', cell: (r) => <span className="tabular">{formatSignedRwf(r.amount_rwf, lng)}</span> },
            { key: 'bal', header: t('admin.col.balanceAfter'), className: 'text-right', cell: (r) => <span className="tabular">{formatRwf(r.balance_after_rwf, lng)}</span> },
          ]}
        />
      )}

      <SectionHeader>{t('admin.customer.payments')}</SectionHeader>
      {q.data.payments.length === 0 ? (
        <EmptyState title={t('admin.customer.noPayments')} />
      ) : (
        <DataTable
          label={t('admin.customer.payments')}
          rows={q.data.payments}
          rowKey={(r) => r.id}
          columns={[
            { key: 'when', header: t('admin.col.when'), cell: (r) => <span className="tabular text-xs">{formatDateTime(r.created_at, lng)}</span> },
            { key: 'ref', header: t('admin.col.reference'), cell: (r) => r.reference },
            { key: 'amt', header: t('admin.col.amount'), className: 'text-right', cell: (r) => <span className="tabular">{formatRwf(r.amount_rwf, lng)}</span> },
            { key: 'st', header: t('admin.col.status'), cell: (r) => t(`admin.paymentStatus.${r.status}`, { defaultValue: r.status }) },
          ]}
        />
      )}

      <SectionHeader>{t('admin.customer.sessions')}</SectionHeader>
      {q.data.sessions.length === 0 ? (
        <EmptyState title={t('admin.sessionsEmpty')} />
      ) : (
        <Card>
          <ul className="-my-3 divide-y divide-slate-200/70">
            {q.data.sessions.map((s) => (
              <li key={s.id}>
                <SessionLink r={s} place max={Math.max(...q.data.sessions.map((x) => x.energy_wh), 1)} />
              </li>
            ))}
          </ul>
        </Card>
      )}
      </div>
      </div>

      <ReasonDialog
        open={dialog !== null}
        title={t(`admin.customer.dialog.${dialog ?? 'adjust'}`)}
        description={t(`admin.customer.dialogDesc.${dialog ?? 'adjust'}`)}
        confirmLabel={t('common.confirm')}
        tone={dialog === 'suspend' ? 'danger' : 'primary'}
        busy={act.isPending}
        error={act.error}
        extraValid={dialog !== 'adjust' || amountOk}
        extra={
          dialog === 'adjust' ? (
            <Field label={t('admin.customer.amount')} hint={t('admin.customer.amountHint')} error={amount !== '' && !amountOk ? t('admin.customer.amountInvalid') : undefined}>
              {(ctl) => <TextInput {...ctl} inputMode="numeric" autoComplete="off" value={amount} onChange={(e) => setAmount(e.target.value)} />}
            </Field>
          ) : undefined
        }
        onCancel={close}
        onConfirm={(reason) => dialog && act.mutate({ kind: dialog, reason })}
      />
    </>
  )
}

/** /admin/customers: search, then one customer's wallet, ledger, payments and sessions (`?id=`). */
export default function Customers() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const [params, setParams] = useSearchParams()
  const id = params.get('id')
  // The search words can be a phone number: kept in the history entry, never in the address. The top bar's search opens this list the same way.
  const navigate = useNavigate()
  const term = (useLocation().state as { q?: string } | null)?.q ?? ''
  const [q, setQ] = useState(term)
  const [lastTerm, setLastTerm] = useState(term)
  if (term !== lastTerm) {
    setLastTerm(term)
    setQ(term)
  }
  const list = useQuery({
    queryKey: ['admin', 'customers', term],
    enabled: !id,
    queryFn: async ({ signal }) => {
      const data = await api.get<CustomerRow[]>(withQuery('/admin/customers', { q: term || undefined }), { signal })
      return Array.isArray(data) ? data : []
    },
  })

  if (id) {
    return (
      <>
        <BackLink to="/admin/customers">{t('nav.customers')}</BackLink>
        <CustomerPanel key={id} id={id} />
      </>
    )
  }

  return (
    <>
      <PageHeader title={t('nav.customers')} />
      <form
        role="search"
        className="glass-card mb-4 flex items-start gap-3 rounded-tile p-5 sm:px-6"
        onSubmit={(e) => {
          e.preventDefault()
          void navigate('/admin/customers', { state: { q: q.trim() } })
        }}
      >
        <Field label={t('admin.customer.search')} hint={t('admin.customer.searchHint')} className="mb-0 flex-1">
          {(c) => <TextInput {...c} type="search" value={q} onChange={(e) => setQ(e.target.value)} />}
        </Field>
        {/* Level with the field, below its label. */}
        <Button type="submit" className="mt-6">
          <Search aria-hidden="true" />
          {t('admin.search')}
        </Button>
      </form>
      {list.isPending ? (
        <TableSkeleton />
      ) : list.isError ? (
        <ErrorState title={t('admin.loadFailed')} message={adminError(t, list.error)} onRetry={() => void list.refetch()} />
      ) : list.data.length === 0 ? (
        <EmptyState title={t('admin.customer.empty')} />
      ) : (
        <DataTable
          label={t('nav.customers')}
          rows={list.data}
          rowKey={(r) => r.id}
          columns={[
            {
              key: 'name',
              header: t('admin.col.customer'),
              cell: (r) => (
                <span className="flex items-center gap-3 max-md:flex-row-reverse">
                  <Avatar name={r.full_name || r.phone.slice(-2)} />
                  <button type="button" className={cn('min-h-11 rounded-md text-left font-semibold text-navy-900 underline-offset-4 hover:underline', focusRing)} onClick={() => setParams({ id: r.id })}>
                    {r.full_name || r.phone}
                  </button>
                </span>
              ),
            },
            { key: 'phone', header: t('admin.col.phone'), cell: (r) => <span className="tabular">{r.phone}</span> },
            { key: 'bal', header: t('admin.customer.balance'), className: 'text-right', cell: (r) => <span className="tabular">{formatRwf(r.balance_rwf, lng)}</span> },
            { key: 'st', header: t('admin.col.status'), cell: (r) => (r.suspended ? <Badge tone="danger">{t('admin.customer.suspended')}</Badge> : <Badge tone="success">{t('admin.customer.active')}</Badge>) },
          ]}
        />
      )}
    </>
  )
}
