import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { Backdrop } from '../components/Backdrop'
import { EmptyState } from '../components/EmptyState'
import { Logo } from '../components/Logo'

export function NotFound() {
  const { t } = useTranslation()
  return (
    <main id="main" className="relative isolate mx-auto flex min-h-dvh max-w-md flex-col items-center justify-center gap-6 p-6">
      <Backdrop />
      <Logo />
      <h1 className="text-2xl font-bold text-navy-900">{t('common.notFoundTitle')}</h1>
      <EmptyState
        title={t('common.notFoundBody')}
        action={
          <Link to="/" className="font-semibold text-brand-800 underline underline-offset-4">
            {t('common.goHome')}
          </Link>
        }
      />
    </main>
  )
}
