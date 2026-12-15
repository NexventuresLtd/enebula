import { Link, Outlet } from 'react-router'
import { useTranslation } from 'react-i18next'
import { Backdrop } from '../components/Backdrop'
import { focusRing } from '../components/Button'
import { LanguageSwitcher } from '../components/LanguageSwitcher'
import { LegalLinks } from '../components/LegalLinks'
import { Logo } from '../components/Logo'
import { PoweredBy } from '../components/PoweredBy'
import { ScrollTop } from '../components/ScrollTop'
import { SkipLink } from '../components/SkipLink'
import { cn } from '../lib/cn'
import { useScroll } from '../lib/motion'

/** Public frame for /terms and /privacy: readable without signing in. */
export function LegalLayout() {
  const { t } = useTranslation()
  const scrolled = useScroll()
  return (
    <div className="relative isolate flex min-h-dvh flex-col">
      <Backdrop />
      <SkipLink />
      <header className="glass page-width sticky top-3 z-30 mt-3 flex h-16 items-center justify-between gap-3 overflow-hidden rounded-full pr-3 pl-4">
        <Logo />
        <LanguageSwitcher />
        {/* How far through the text the reader is. */}
        <span aria-hidden="true" className="absolute inset-x-6 bottom-0 h-0.5 origin-left rounded-full bg-brand-600" style={{ transform: 'scaleX(var(--scroll, 0))' }} />
      </header>
      <main id="main" tabIndex={-1} className="page-width flex-1 py-8 focus:outline-none">
        <Outlet />
      </main>
      <footer>
        <div className="page-width flex flex-wrap items-center justify-between gap-3 py-6">
          <LegalLinks />
          <Link to="/" className={cn('rounded text-sm font-semibold text-brand-800 hover:underline', focusRing)}>
            {t('legal.backToApp')}
          </Link>
        </div>
        <PoweredBy className="page-width pb-6" />
      </footer>
      <ScrollTop show={scrolled} className="right-5 bottom-5" />
    </div>
  )
}
