import { useTranslation } from 'react-i18next'
import { CloudAlert, RotateCw } from 'lucide-react'
import { Button } from './Button'
import { IconTile } from './IconTile'

/** A failed load: the message and a retry button. The frame around it stays usable. */
export function ErrorState({ message, onRetry, title }: { message?: string; onRetry?: () => void; title?: string }) {
  const { t } = useTranslation()
  return (
    <div role="alert" className="animate-fade rounded-2xl border border-danger-600/25 bg-danger-50/90 px-6 py-8 text-center">
      <IconTile icon={CloudAlert} tone="danger" size="lg" className="mb-4 bg-white" />
      <p className="text-base font-semibold text-danger-700">{title ?? t('states.loadFailed')}</p>
      {message && <p className="mt-1 text-sm text-slate-700">{message}</p>}
      {onRetry && (
        <div className="mt-4 flex justify-center">
          <Button variant="outline" onClick={onRetry}>
            <RotateCw aria-hidden="true" />
            {t('common.tryAgain')}
          </Button>
        </div>
      )}
    </div>
  )
}
