import { useState } from 'react'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { useTranslation } from './i18n'

/**
 * A password the API gives out once. It stays only in the caller's state until
 * "I have saved it" (or leaving the page); it is never stored or cached.
 */
export function SecretCard({ label, secret, onDone }: { label: string; secret: string; onDone: () => void }) {
  const { t } = useTranslation()
  const [copy, setCopy] = useState<'idle' | 'copied' | 'failed'>('idle')
  async function copyIt() {
    try {
      await navigator.clipboard.writeText(secret)
      setCopy('copied')
    } catch {
      setCopy('failed') // no clipboard (plain http) or refused
    }
  }
  return (
    <Card className="mb-4 border-warning-600">
      <p role="status" className="text-sm font-semibold text-navy-900">
        {label}
      </p>
      <div className="mt-3 flex flex-wrap items-center gap-3">
        <code className="select-all break-all rounded bg-slate-100 px-2 py-1 text-sm">{secret}</code>
        <Button size="sm" variant="outline" onClick={() => void copyIt()}>
          {copy === 'copied' ? t('admin.secret.copied') : t('admin.secret.copy')}
        </Button>
        <Button size="sm" variant="ghost" onClick={onDone}>
          {t('admin.secret.done')}
        </Button>
      </div>
      {copy === 'failed' && (
        <p role="alert" className="mt-2 text-sm text-danger-700">
          {t('admin.secret.copyFailed')}
        </p>
      )}
    </Card>
  )
}
