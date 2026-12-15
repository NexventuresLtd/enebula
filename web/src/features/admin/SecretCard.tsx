import { useState } from 'react'
import { Check, Copy } from 'lucide-react'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { useTranslation } from './i18n'

/**
 * A password the API gives out once. It stays only in the caller's state until
 * "I have saved it" (or leaving the page); it is never stored or cached.
 */
export function SecretCard({ label, secret, onDone }: { label: string; secret: string; onDone: () => void }) {
  const { t } = useTranslation()
  // Remembers which password it is about: a new one in the same card starts as not copied.
  const [result, setResult] = useState<{ secret: string; copy: 'copied' | 'failed' } | null>(null)
  const copy = result?.secret === secret ? result.copy : 'idle'
  async function copyIt() {
    try {
      await navigator.clipboard.writeText(secret)
      setResult({ secret, copy: 'copied' })
    } catch {
      setResult({ secret, copy: 'failed' }) // no clipboard (plain http) or refused
    }
  }
  return (
    <Card className="mb-4 animate-pop border-warning-600/50">
      <p role="status" className="text-sm font-semibold text-navy-900">
        {label}
      </p>
      <div className="mt-3 flex flex-wrap items-center gap-3">
        <code className="select-all break-all rounded-lg bg-slate-900/5 px-3 py-2 text-base font-semibold text-navy-900">{secret}</code>
        <Button size="sm" variant="outline" onClick={() => void copyIt()}>
          {copy === 'copied' ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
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
