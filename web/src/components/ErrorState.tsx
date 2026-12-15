import { useTranslation } from 'react-i18next'
import { Button } from './Button'

/** A failed load: the message and a retry button. The frame around it stays usable. */
export function ErrorState({ message, onRetry, title }: { message?: string; onRetry?: () => void; title?: string }) {
  const { t } = useTranslation()
  return (
    <div role="alert" className="rounded-xl border border-danger-600/30 bg-danger-50 px-6 py-8 text-center">
      <p className="text-base font-semibold text-danger-700">{title ?? t('states.loadFailed')}</p>
      {message && <p className="mt-1 text-sm text-slate-700">{message}</p>}
      {onRetry && (
        <div className="mt-4 flex justify-center">
          <Button variant="outline" onClick={onRetry}>
            {t('common.tryAgain')}
          </Button>
        </div>
      )}
    </div>
  )
}
