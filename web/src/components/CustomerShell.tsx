import { Link, NavLink, Outlet, useLocation, useMatches } from 'react-router'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../app/auth.store'
import { cn } from '../lib/cn'
import { AccountMenu } from './AccountMenu'
import { Backdrop } from './Backdrop'
import { focusRing } from './Button'
import { HistoryIcon, MapIcon, ScanIcon, UserIcon, WalletIcon } from './icons'
import { LanguageSwitcher } from './LanguageSwitcher'
import { Logo } from './Logo'
import { SkipLink } from './SkipLink'

const TABS = [
  { to: '/', key: 'nav.map', Icon: MapIcon, end: true },
  { to: '/wallet', key: 'nav.wallet', Icon: WalletIcon, end: false },
  { to: '/scan', key: 'nav.charge', Icon: ScanIcon, end: false },
  { to: '/history', key: 'nav.history', Icon: HistoryIcon, end: false },
  { to: '/account', key: 'nav.account', Icon: UserIcon, end: false },
] as const

/** Mobile-first customer frame: top bar, content, and the tabs: a bottom bar on a phone, inside the top bar on a wide screen. */
export function CustomerShell() {
  const { t } = useTranslation()
  const signedIn = useAuth((s) => s.status === 'authenticated')
  const { pathname } = useLocation()
  // A route with `handle: { fullBleed: true }` (the map) uses the whole screen between the bars.
  const fullBleed = useMatches().some((m) => (m.handle as { fullBleed?: boolean } | undefined)?.fullBleed)
  return (
    <div className={cn('relative isolate flex flex-col', fullBleed ? 'h-dvh' : 'min-h-dvh')}>
      <Backdrop />
      <SkipLink />
      <header className="glass sticky top-0 z-30 border-x-0 border-t-0">
        <div className="mx-auto flex h-14 max-w-6xl items-center justify-between gap-3 px-4">
          <Logo />
          <div className="flex items-center gap-2">
            <LanguageSwitcher />
            {signedIn ? (
              <AccountMenu />
            ) : (
              <Link to="/signin" className={cn('inline-flex min-h-11 items-center rounded-xl px-3 text-sm font-semibold text-brand-800 transition-colors hover:bg-brand-50', focusRing)}>
                {t('account.signIn')}
              </Link>
            )}
          </div>
        </div>
      </header>
      <main
        id="main"
        tabIndex={-1}
        className={cn(
          'w-full flex-1 focus:outline-none',
          fullBleed ? 'flex min-h-0 flex-col pb-[calc(3.5rem+env(safe-area-inset-bottom))] xl:pb-0' : 'mx-auto max-w-xl px-4 pt-5 pb-28 xl:pt-8 xl:pb-12',
        )}
      >
        {/* Keyed by page, so each one arrives with the same short rise; the map keeps its place. */}
        {fullBleed ? (
          <Outlet />
        ) : (
          <div key={pathname} className="animate-rise">
            <Outlet />
          </div>
        )}
      </main>
      <nav aria-label={t('nav.customer')} className="fixed inset-x-0 bottom-0 z-30 max-xl:glass max-xl:border-x-0 max-xl:border-b-0 max-xl:pb-[env(safe-area-inset-bottom)] xl:inset-x-auto xl:top-1.5 xl:bottom-auto xl:left-1/2 xl:-translate-x-1/2">
        <ul className="mx-auto grid max-w-xl grid-cols-5 xl:flex xl:gap-1">
          {TABS.map(({ to, key, Icon, end }) => (
            <li key={to}>
              <NavLink
                to={to}
                end={end}
                className={({ isActive }) =>
                  cn(
                    'group flex min-h-14 flex-col items-center justify-center gap-0.5 rounded-xl text-center text-[11px] leading-tight font-medium transition-colors xl:min-h-11 xl:flex-row xl:gap-2 xl:px-3 xl:text-left xl:text-sm',
                    isActive ? 'text-brand-800 xl:bg-brand-100' : 'text-slate-600 hover:text-slate-900 xl:hover:bg-slate-900/5',
                    focusRing,
                  )
                }
              >
                {({ isActive }) => (
                  <>
                    <span className={cn('flex h-7 w-12 items-center justify-center rounded-full transition-colors duration-200 xl:w-auto xl:bg-transparent', isActive ? 'bg-brand-100' : 'group-hover:bg-slate-900/5')}>
                      <Icon className={cn('size-5.5 transition-transform duration-200 ease-out-soft', isActive && 'scale-105')} />
                    </span>
                    {t(key)}
                  </>
                )}
              </NavLink>
            </li>
          ))}
        </ul>
      </nav>
    </div>
  )
}
