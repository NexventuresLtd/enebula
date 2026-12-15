import { useEffect, useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { ArrowLeft, TriangleAlert } from 'lucide-react'
import { Badge } from '../../components/Badge'
import { Button, focusRing } from '../../components/Button'
import { ConfirmDialog } from '../../components/ConfirmDialog'
import { EmptyState } from '../../components/EmptyState'
import { ErrorState } from '../../components/ErrorState'
import { Field } from '../../components/Field'
import { FormError } from '../../components/FormError'
import { Skeleton } from '../../components/Skeleton'
import { cn } from '../../lib/cn'
import { adminError, useTranslation } from './i18n'
import { REASON_MAX, REASON_MIN, reasonValid, textareaClass } from './reason'
import type { usePaged } from './usePaged'

/** The visible tag on every simulated charger or session. */
export function SimulatedTag() {
  const { t } = useTranslation()
  return (
    <Badge tone="warning" className="ml-1.5">
      {t('admin.simulated')}
    </Badge>
  )
}

export interface Column<T> {
  key: string
  header: ReactNode
  cell: (row: T) => ReactNode
  className?: string
}

/**
 * A table that fits any screen: on a phone every row becomes a card with the
 * column's name beside each value (the roles keep it a table for screen readers).
 */
export function DataTable<T>({ label, columns, rows, rowKey }: { label: string; columns: Column<T>[]; rows: T[]; rowKey: (row: T) => string }) {
  return (
    <div role="region" aria-label={label} tabIndex={0} className="glass-card animate-rise overflow-x-auto rounded-tile max-md:overflow-visible max-md:bg-transparent max-md:shadow-none focus-visible:ring-2 focus-visible:ring-brand-700 focus-visible:outline-none">
      <table role="table" className="w-full text-left text-sm max-md:block">
        <caption className="sr-only">{label}</caption>
        <thead role="rowgroup" className="max-md:sr-only">
          <tr role="row" className="border-b border-slate-200/80">
            {columns.map((c) => (
              <th key={c.key} role="columnheader" scope="col" className={cn('px-4 pt-5 pb-3.5 text-xs font-medium whitespace-nowrap text-slate-600 first:pl-6 last:pr-6', c.className)}>
                {c.header}
              </th>
            ))}
          </tr>
        </thead>
        <tbody role="rowgroup" className="divide-y divide-slate-200/60 max-md:block max-md:space-y-3 max-md:divide-y-0">
          {rows.map((r) => (
            <tr key={rowKey(r)} role="row" className="transition-colors hover:bg-canvas/80 max-md:block max-md:rounded-tile max-md:bg-white max-md:px-5 max-md:py-3">
              {columns.map((c) => (
                <td
                  key={c.key}
                  role="cell"
                  data-label={typeof c.header === 'string' ? c.header : undefined}
                  className={cn(
                    'px-4 py-3.5 align-middle text-slate-800 first:pl-6 last:pr-6',
                    'max-md:flex max-md:items-center max-md:justify-between max-md:gap-5 max-md:px-0! max-md:py-1.5 max-md:text-right max-md:before:shrink-0 max-md:before:text-left max-md:before:text-xs max-md:before:font-normal max-md:before:text-slate-600 max-md:before:content-[attr(data-label)]',
                    c.className,
                  )}
                >
                  <div className="min-w-0">{c.cell(r)}</div>
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

/** The filters above a list, in one white bar. */
export function Filters({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={cn('glass-card mb-4 grid gap-x-5 rounded-tile px-5 pt-4 sm:grid-cols-2 sm:px-6 xl:grid-cols-3', className)}>{children}</div>
}

export function TableSkeleton() {
  const { t } = useTranslation()
  return (
    <div role="status" aria-busy="true" className="space-y-3">
      <span className="sr-only">{t('common.loading')}</span>
      <Skeleton className="h-12 w-full" />
      <Skeleton className="h-12 w-full" />
      <Skeleton className="h-12 w-full" />
    </div>
  )
}

/** Loading, error, empty and "load more" around a paged list. */
export function PagedView<T>({ paged, empty, children }: { paged: ReturnType<typeof usePaged<T>>; empty: string; children: (rows: T[]) => ReactNode }) {
  const { t } = useTranslation()
  const { query, rows, total } = paged
  if (query.isPending) return <TableSkeleton />
  if (query.isError && rows.length === 0) return <ErrorState title={t('admin.loadFailed')} message={adminError(t, query.error)} onRetry={() => void query.refetch()} />
  if (rows.length === 0) return <EmptyState title={empty} />
  return (
    <>
      {children(rows)}
      {query.hasNextPage && (
        <div className="mt-4 text-center">
          <p className="tabular mb-2 text-sm text-slate-600">{t('admin.showing', { shown: rows.length, total })}</p>
          <Button variant="outline" busy={query.isFetchingNextPage} onClick={() => void query.fetchNextPage()}>
            {query.isFetchingNextPage ? t('common.loading') : t('admin.loadMore')}
          </Button>
        </div>
      )}
    </>
  )
}

function ReasonField({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const { t } = useTranslation()
  // Mounted only while the dialog is open: the text starts empty each time.
  useEffect(() => () => onChange(''), [onChange])
  return (
    <Field label={t('admin.reason')} hint={t('admin.reasonHint', { min: REASON_MIN, max: REASON_MAX })}>
      {(c) => <textarea {...c} rows={3} maxLength={REASON_MAX + 50} className={textareaClass} value={value} onChange={(e) => onChange(e.target.value)} />}
    </Field>
  )
}

/**
 * A confirm dialog that cannot be confirmed without a reason (3 to 200
 * characters), which the API keeps in the audit trail. Focus is trapped and
 * returned to the opener by ConfirmDialog. `extra` holds more fields;
 * `extraValid` says whether they are filled in.
 */
export function ReasonDialog({
  open,
  title,
  description,
  confirmLabel,
  tone = 'primary',
  busy,
  error,
  extra,
  extraValid = true,
  onConfirm,
  onCancel,
}: {
  open: boolean
  title: string
  description?: ReactNode
  confirmLabel: string
  tone?: 'primary' | 'danger'
  busy?: boolean
  error?: unknown
  extra?: ReactNode
  extraValid?: boolean
  onConfirm: (reason: string) => void
  onCancel: () => void
}) {
  const { t } = useTranslation()
  const [reason, setReason] = useState('')
  const ok = reasonValid(reason)
  return (
    <ConfirmDialog
      open={open}
      title={title}
      description={description}
      confirmLabel={confirmLabel}
      tone={tone}
      busy={busy}
      confirmDisabled={!ok || !extraValid}
      onConfirm={() => ok && extraValid && onConfirm(reason.trim())}
      onCancel={onCancel}
    >
      {extra}
      <ReasonField value={reason} onChange={setReason} />
      <FormError>{error ? adminError(t, error) : undefined}</FormError>
    </ConfirmDialog>
  )
}

/** A warning that a list or file leaves something out. */
export function Notice({ children }: { children: ReactNode }) {
  return (
    <p role="status" className="my-3 flex items-start gap-2 rounded-xl bg-warning-50 px-3 py-2.5 text-sm text-warning-800 ring-1 ring-warning-600/20 ring-inset">
      <TriangleAlert aria-hidden="true" className="mt-0.5 size-4 shrink-0" />
      <span>{children}</span>
    </p>
  )
}

/** A key/value row. */
export function Row({ label, children }: { label: ReactNode; children: ReactNode }) {
  return (
    <div className="flex items-baseline justify-between gap-4 py-2.5 text-sm break-inside-avoid">
      <dt className="text-slate-600">{label}</dt>
      <dd className="tabular text-right font-semibold text-slate-900">{children}</dd>
    </div>
  )
}

/** A way back to a list. */
export function BackLink({ to, children }: { to: string; children: ReactNode }) {
  return (
    <Link to={to} className={cn('mb-3 inline-flex min-h-11 items-center gap-1.5 rounded-lg pr-3 text-sm font-semibold text-brand-800 hover:underline', focusRing)}>
      <ArrowLeft aria-hidden="true" className="size-4" />
      {children}
    </Link>
  )
}
