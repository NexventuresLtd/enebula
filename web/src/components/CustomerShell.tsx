import { Link, NavLink, Outlet, useMatches } from 'react-router'
import { useTranslation } from 'react-i18next'
import { useAuth } from '../app/auth.store'
import { cn } from '../lib/cn'
import { AccountMenu } from './AccountMenu'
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

/** Mobile-first customer frame: top bar, content, bottom tab bar. */
export function CustomerShell() {
  const { t } = useTranslation()
  const signedIn = useAuth((s) => s.status === 'authenticated')
  // A route with `handle: { fullBleed: true }` (the map) uses the whole screen between the bars.
  const fullBleed = useMatches().some((m) => (m.handle as { fullBleed?: boolean } | undefined)?.fullBleed)
  return (
    <div className={cn('flex flex-col bg-slate-50', fullBleed ? 'h-dvh' : 'min-h-dvh')}>
      <SkipLink />
      <header className="sticky top-0 z-30 border-b border-slate-200 bg-white">
        <div className="mx-auto flex h-14 max-w-xl items-center justify-between gap-3 px-4">
          <Logo />
          <div className="flex items-center gap-2">
            <LanguageSwitcher />
            {signedIn ? (
              <AccountMenu />
            ) : (
              <Link to="/signin" className={cn('inline-flex min-h-11 items-center rounded-lg px-3 text-sm font-semibold text-brand-700 hover:bg-brand-50', focusRing)}>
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
          fullBleed ? 'flex min-h-0 flex-col pb-[calc(3.5rem+env(safe-area-inset-bottom))]' : 'mx-auto max-w-xl px-4 pt-5 pb-28',
        )}
      >
        <Outlet />
      </main>
      <nav aria-label={t('nav.customer')} className="fixed inset-x-0 bottom-0 z-30 border-t border-slate-200 bg-white pb-[env(safe-area-inset-bottom)]">
        <ul className="mx-auto grid max-w-xl grid-cols-5">
          {TABS.map(({ to, key, Icon, end }) => (
            <li key={to}>
              <NavLink
                to={to}
                end={end}
                className={({ isActive }) =>
                  cn(
                    'flex min-h-14 flex-col items-center justify-center gap-0.5 border-t-2 text-xs font-medium',
                    isActive ? 'border-brand-600 text-brand-700' : 'border-transparent text-slate-500 hover:text-slate-800',
                    focusRing,
                  )
                }
              >
                <Icon className="size-6" />
                {t(key)}
              </NavLink>
            </li>
          ))}
        </ul>
      </nav>
    </div>
  )
}
