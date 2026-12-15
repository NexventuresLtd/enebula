import { useTranslation } from 'react-i18next'
import { CloudAlert, RotateCw } from 'lucide-react'
import { Button } from './Button'
import { IconTile } from './IconTile'

/** A failed load: the message and a retry button. The frame around it stays usable. */
export function ErrorState({ message, onRetry, title }: { message?: string; onRetry?: () => void; title?: string }) {
  const { t } = useTranslation()
  return (
    <div role="alert" className="animate-fade rounded-tile bg-blush px-6 py-10 text-center">
      <IconTile icon={CloudAlert} tone="danger" size="lg" className="mb-4 rounded-full bg-white" />
      <p className="font-display text-lg font-semibold text-navy-900">{title ?? t('states.loadFailed')}</p>
      {message && <p className="mt-1 text-sm text-slate-800">{message}</p>}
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
