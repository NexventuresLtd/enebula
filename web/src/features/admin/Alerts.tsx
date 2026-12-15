import { useState } from 'react'
import { Link } from 'react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useAuth } from '../../app/auth.store'
import { Button } from '../../components/Button'
import { Field, inputClass } from '../../components/Field'
import { PageHeader } from '../../components/PageHeader'
import { useToast } from '../../components/toast-context'
import { api } from '../../lib/api'
import { formatDateTime } from '../../lib/format'
import { useTranslation } from './i18n'
import { Severity } from './Severity'
import type { Alert } from './types'
import { usePaged } from './usePaged'
import { DataTable, Filters, PagedView, ReasonDialog } from './ui'

/** The page for an alert's subject ("session:<id>"), or null when there is none or the role may not open it. */
function subjectPath(subject: string, permissions: readonly string[]): string | null {
  const i = subject.indexOf(':')
  const id = encodeURIComponent(subject.slice(i + 1))
  if (i < 0 || id === '') return null
  switch (subject.slice(0, i)) {
    case 'session':
      return `/admin/sessions?id=${id}`
    case 'charger':
      return `/admin/chargers/${id}`
    case 'payment':
      return permissions.includes('finance:read') ? '/admin/payments' : null
    default:
      return null
  }
}

/** /admin/alerts: what needs staff attention, newest first; acknowledging one needs a reason. */
export default function Alerts() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const qc = useQueryClient()
  const toast = useToast()
  const permissions = useAuth((s) => s.user?.permissions) ?? []
  const canAck = permissions.includes('chargers:control')
  const [resolved, setResolved] = useState(false)
  const [target, setTarget] = useState<Alert | null>(null)
  const paged = usePaged<Alert>('alerts', '/admin/alerts', { resolved: String(resolved) }, 15_000)
  const ack = useMutation({
    mutationFn: ({ id, reason }: { id: string; reason: string }) => api.post(`/admin/alerts/${encodeURIComponent(id)}/acknowledge`, { reason }),
    onSuccess: () => {
      toast.show({ message: t('admin.alerts.acked'), tone: 'success' })
      setTarget(null)
      void qc.invalidateQueries({ queryKey: ['admin'] })
    },
  })

  return (
    <>
      <PageHeader title={t('nav.alerts')} />
      <Filters>
        <Field label={t('admin.alerts.show')}>
          {(c) => (
            <select {...c} className={inputClass} value={String(resolved)} onChange={(e) => setResolved(e.target.value === 'true')}>
              <option value="false">{t('admin.alerts.open')}</option>
              <option value="true">{t('admin.alerts.resolved')}</option>
            </select>
          )}
        </Field>
      </Filters>
      <PagedView paged={paged} empty={resolved ? t('admin.alerts.empty') : t('admin.dash.noAlerts')}>
        {(rows) => (
          <DataTable
            label={t('nav.alerts')}
            rows={rows}
            rowKey={(r) => r.id}
            columns={[
              { key: 'sev', header: t('admin.alerts.severity'), cell: (r) => <Severity severity={r.severity} /> },
              {
                key: 'what',
                header: t('admin.alerts.what'),
                cell: (r) => {
                  const to = subjectPath(r.subject_id, permissions)
                  return (
                    <>
                      <span className="font-semibold text-navy-900">{t(`admin.alertCode.${r.code}`, { defaultValue: r.code })}</span>
                      <div className="text-xs text-slate-600">{r.message}</div>
                      {to && (
                        <Link className="inline-flex min-h-8 items-center text-xs font-semibold text-brand-800 underline underline-offset-2" to={to}>
                          {t('admin.alerts.view')}
                        </Link>
                      )}
                    </>
                  )
                },
              },
              { key: 'when', header: t('admin.col.when'), cell: (r) => <span className="tabular text-xs">{formatDateTime(r.created_at, lng)}</span> },
              resolved
                ? { key: 'res', header: t('admin.alerts.resolved'), cell: (r) => <span className="tabular text-xs">{formatDateTime(r.resolved_at, lng)}</span> }
                : {
                    key: 'act',
                    header: t('admin.col.actions'),
                    cell: (r) =>
                      canAck ? (
                        <Button size="sm" variant="outline" onClick={() => setTarget(r)}>
                          {t('admin.alerts.acknowledge')}
                        </Button>
                      ) : null,
                  },
            ]}
          />
        )}
      </PagedView>
      <ReasonDialog
        open={target !== null}
        title={t('admin.alerts.ackTitle')}
        description={
          <>
            <p className="font-semibold">{target?.message}</p>
            <p className="mt-1">{t('admin.alerts.ackDesc')}</p>
          </>
        }
        confirmLabel={t('admin.alerts.acknowledge')}
        busy={ack.isPending}
        error={ack.error}
        onCancel={() => {
          ack.reset()
          setTarget(null)
        }}
        onConfirm={(reason) => target && ack.mutate({ id: target.id, reason })}
      />
    </>
  )
}
