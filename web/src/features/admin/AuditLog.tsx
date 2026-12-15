import { useState } from 'react'
import { Field, TextInput } from '../../components/Field'
import { PageHeader } from '../../components/PageHeader'
import { formatDateTime } from '../../lib/format'
import { useTranslation } from './i18n'
import type { AuditEntry } from './types'
import { usePaged } from './usePaged'
import { DataTable, Filters, PagedView } from './ui'

/** /admin/audit: who did what, newest first; exact filters on action and target. */
export default function AuditLog() {
  const { t, i18n } = useTranslation()
  const lng = i18n.resolvedLanguage ?? i18n.language
  const [action, setAction] = useState('')
  const [target, setTarget] = useState('')
  const paged = usePaged<AuditEntry>('audit', '/admin/audit-logs', { action: action.trim() || undefined, target: target.trim() || undefined })
  return (
    <>
      <PageHeader title={t('nav.audit')} />
      <Filters className="xl:grid-cols-2">
        <Field label={t('admin.audit.action')} hint={t('admin.audit.exact')}>
          {(c) => <TextInput {...c} value={action} onChange={(e) => setAction(e.target.value)} />}
        </Field>
        <Field label={t('admin.audit.target')} hint={t('admin.audit.exact')}>
          {(c) => <TextInput {...c} value={target} onChange={(e) => setTarget(e.target.value)} />}
        </Field>
      </Filters>
      <PagedView paged={paged} empty={t('admin.audit.empty')}>
        {(rows) => (
          <DataTable
            label={t('nav.audit')}
            rows={rows}
            rowKey={(r) => String(r.id)}
            columns={[
              { key: 'when', header: t('admin.col.when'), cell: (r) => <span className="tabular text-xs">{formatDateTime(r.created_at, lng)}</span> },
              { key: 'actor', header: t('admin.audit.actor'), cell: (r) => (r.actor_role ? t(`roles.${r.actor_role}`, { defaultValue: r.actor_role }) : t('admin.audit.system')) },
              { key: 'action', header: t('admin.audit.action'), cell: (r) => <code className="text-xs">{r.action}</code> },
              { key: 'target', header: t('admin.audit.target'), cell: (r) => <span className="break-all text-xs">{r.target}</span> },
              { key: 'reason', header: t('admin.col.reason'), cell: (r) => (typeof r.detail?.reason === 'string' ? r.detail.reason : typeof r.detail?.note === 'string' ? r.detail.note : '—') },
            ]}
          />
        )}
      </PagedView>
    </>
  )
}
