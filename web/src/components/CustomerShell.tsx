import { Link, NavLink, Outlet } from 'react-router'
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
  return (
    <div className="flex min-h-dvh flex-col bg-slate-50">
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
      <main id="main" tabIndex={-1} className="mx-auto w-full max-w-xl flex-1 px-4 pt-5 pb-28 focus:outline-none">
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
