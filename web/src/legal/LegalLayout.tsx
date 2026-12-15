import { Link, Outlet } from 'react-router'
import { useTranslation } from 'react-i18next'
import { focusRing } from '../components/Button'
import { LanguageSwitcher } from '../components/LanguageSwitcher'
import { LegalLinks } from '../components/LegalLinks'
import { Logo } from '../components/Logo'
import { SkipLink } from '../components/SkipLink'
import { cn } from '../lib/cn'

/** Public frame for /terms and /privacy: readable without signing in. */
export function LegalLayout() {
  const { t } = useTranslation()
  return (
    <div className="flex min-h-dvh flex-col bg-white">
      <SkipLink />
      <header className="border-b border-slate-200">
        <div className="mx-auto flex h-14 max-w-3xl items-center justify-between gap-3 px-4">
          <Logo />
          <LanguageSwitcher />
        </div>
      </header>
      <main id="main" tabIndex={-1} className="flex-1 px-4 py-8 focus:outline-none">
        <Outlet />
      </main>
      <footer className="border-t border-slate-200">
        <div className="mx-auto flex max-w-3xl flex-wrap items-center justify-between gap-3 px-4 py-6">
          <LegalLinks />
          <Link to="/" className={cn('rounded text-sm font-semibold text-brand-700 hover:underline', focusRing)}>
            {t('legal.backToApp')}
          </Link>
        </div>
      </footer>
    </div>
  )
}
