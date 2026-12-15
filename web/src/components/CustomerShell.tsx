import { Link, NavLink, Outlet, useLocation, useMatches } from 'react-router'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../app/auth.store'
import { cn } from '../lib/cn'
import { useScroll } from '../lib/motion'
import { AccountMenu } from './AccountMenu'
import { Backdrop } from './Backdrop'
import { focusRing } from './Button'
import { HistoryIcon, MapIcon, ScanIcon, UserIcon, WalletIcon } from './icons'
import { LanguageSwitcher } from './LanguageSwitcher'
import { Logo } from './Logo'
import { PoweredBy } from './PoweredBy'
import { ScrollTop } from './ScrollTop'
import { SkipLink } from './SkipLink'

const TABS = [
  { to: '/', key: 'nav.map', Icon: MapIcon, end: true },
  { to: '/wallet', key: 'nav.wallet', Icon: WalletIcon, end: false },
  { to: '/scan', key: 'nav.charge', Icon: ScanIcon, end: false },
  { to: '/history', key: 'nav.history', Icon: HistoryIcon, end: false },
  { to: '/account', key: 'nav.account', Icon: UserIcon, end: false },
] as const

/**
 * Customer frame: a floating glass bar, the page at 11/12 of the width, and the
 * tabs: a floating dock on a phone, inside the top bar on a wide screen.
 */
export function CustomerShell() {
  const { t } = useTranslation()
  const signedIn = useAuth((s) => s.status === 'authenticated')
  const scrolled = useScroll()
  const { pathname } = useLocation()
  // A route with `handle: { fullBleed: true }` (the map) fills the height between the bars.
  const fullBleed = useMatches().some((m) => (m.handle as { fullBleed?: boolean } | undefined)?.fullBleed)
  return (
    <div className={cn('relative isolate flex flex-col', fullBleed ? 'h-dvh' : 'min-h-dvh')}>
      <Backdrop />
      <SkipLink />
      <header className={cn('glass page-width sticky top-3 z-30 mt-3 flex h-16 shrink-0 items-center justify-between gap-3 rounded-full pr-3 pl-4 transition-shadow duration-300', scrolled && 'shadow-lift')}>
        <Logo compact={!signedIn} />
        <div className="flex items-center gap-2">
          <LanguageSwitcher />
          {signedIn ? (
            <AccountMenu />
          ) : (
            <Link to="/signin" className={cn('inline-flex min-h-11 items-center rounded-full bg-navy-900 px-5 text-sm font-semibold whitespace-nowrap text-white transition-colors hover:bg-navy-700 max-sm:px-3.5', focusRing)}>
              {t('account.signIn')}
            </Link>
          )}
        </div>
      </header>
      <main
        id="main"
        tabIndex={-1}
        className={cn('page-width flex-1 focus:outline-none', fullBleed ? 'flex min-h-0 flex-col pt-3 pb-[calc(5.75rem+env(safe-area-inset-bottom))] xl:pb-4' : 'pt-7 pb-36 md:pt-10 xl:pb-16')}
      >
        {fullBleed ? (
          <Outlet />
        ) : (
          <div key={pathname} className="animate-rise">
            <Outlet />
          </div>
        )}
      </main>
      {!fullBleed && <PoweredBy className="page-width pb-32 xl:pb-6" />}
      <nav
        aria-label={t('nav.customer')}
        className="fixed inset-x-2 bottom-[calc(0.75rem+env(safe-area-inset-bottom))] z-30 mx-auto max-w-lg rounded-[1.75rem] bg-navy-900 p-1.5 shadow-lift xl:inset-x-auto xl:top-5.5 xl:bottom-auto xl:left-1/2 xl:max-w-none xl:-translate-x-1/2 xl:bg-transparent xl:p-0 xl:shadow-none"
      >
        <ul className="grid grid-cols-5 xl:flex xl:gap-1">
          {TABS.map(({ to, key, Icon, end }) => (
            <li key={to}>
              <NavLink
                to={to}
                end={end}
                className={({ isActive }) =>
                  cn(
                    'group flex min-h-14 flex-col items-center justify-center gap-1 rounded-[1.375rem] text-center text-[0.65rem] leading-tight font-medium tracking-tight transition-colors duration-200 xl:min-h-11 xl:flex-row xl:gap-2 xl:rounded-full xl:px-4 xl:text-left xl:text-sm xl:tracking-normal',
                    isActive ? 'bg-white text-navy-900 xl:bg-navy-900 xl:text-white' : 'text-slate-200 hover:bg-white/10 xl:text-slate-700 xl:hover:bg-slate-900/5 xl:hover:text-navy-900',
                    focusRing,
                  )
                }
              >
                <Icon className="size-5 shrink-0 transition-transform duration-300 ease-out-soft group-hover:scale-112" />
                {t(key)}
              </NavLink>
            </li>
          ))}
        </ul>
      </nav>
      {!fullBleed && <ScrollTop show={scrolled} className="right-4 bottom-24 xl:right-6 xl:bottom-6" />}
    </div>
  )
}
