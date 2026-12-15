import { useEffect, useRef, useState, type ComponentType, type ReactNode } from 'react'
import { NavLink, Outlet, useLocation } from 'react-router'
import { useTranslation } from 'react-i18next'
import { CalendarDays } from 'lucide-react'
import { cn } from '../lib/cn'
import { formatDate } from '../lib/format'
import { AccountMenu } from './AccountMenu'
import { Backdrop } from './Backdrop'
import { focusRing } from './Button'
import { MenuIcon } from './icons'
import { LanguageSwitcher } from './LanguageSwitcher'
import { LegalLinks } from './LegalLinks'
import { Logo } from './Logo'
import { SkipLink } from './SkipLink'

export interface SidebarItem {
  to: string
  labelKey: string
  icon: ComponentType<{ className?: string }>
  end?: boolean
  /** A count of open items beside the label; nothing when 0 or unknown. */
  badge?: number
}

/** Sidebar frame shared by the admin console and the partner portal. */
export function SidebarShell({ home, areaLabel, navLabel, items, children }: { home: string; areaLabel: string; navLabel: string; items: SidebarItem[]; children?: ReactNode }) {
  const { t, i18n } = useTranslation()
  const [open, setOpen] = useState(false)
  const { pathname } = useLocation()
  const drawer = useRef<HTMLDivElement>(null)
  const menuButton = useRef<HTMLButtonElement>(null)
  const wasOpen = useRef(false)

  // Opening moves focus into the drawer; closing returns it to the menu button.
  useEffect(() => {
    if (open) {
      drawer.current?.querySelector<HTMLElement>('a[href], button:not([disabled])')?.focus()
    } else if (wasOpen.current) {
      menuButton.current?.focus()
    }
    wasOpen.current = open
  }, [open])

  const nav = (
    <nav aria-label={navLabel} className="flex-1 overflow-y-auto px-3 py-4">
      <ul className="space-y-1">
        {items.map((it) => (
          <li key={it.to}>
            <NavLink
              to={it.to}
              end={it.end}
              onClick={() => setOpen(false)}
              className={({ isActive }) =>
                cn(
                  'group relative flex min-h-11 items-center gap-3 rounded-xl px-3 py-2 text-sm font-medium transition-colors duration-150',
                  'before:absolute before:inset-y-2.5 before:left-0 before:w-1 before:rounded-full before:bg-brand-400 before:transition-opacity before:duration-200',
                  isActive ? 'bg-white/12 text-white ring-1 ring-inset ring-white/15 before:opacity-100' : 'text-slate-300 before:opacity-0 hover:bg-white/7 hover:text-white',
                  focusRing,
                  'focus-visible:ring-offset-navy-900',
                )
              }
            >
              <it.icon aria-hidden="true" className="size-5 shrink-0 opacity-90 transition-transform duration-200 group-hover:scale-110" />
              {t(it.labelKey)}
              {!!it.badge && (
                <>
                  {' '}
                  <span className="tabular ml-auto rounded-full bg-danger-700 px-2 py-0.5 text-xs font-semibold text-white">
                    <span aria-hidden="true">{it.badge > 99 ? '99+' : it.badge}</span>
                    <span className="sr-only">{t('nav.openCount', { count: it.badge })}</span>
                  </span>
                </>
              )}
            </NavLink>
          </li>
        ))}
      </ul>
    </nav>
  )

  const sidebar = (
    <div className="brand-panel flex h-full flex-col md:rounded-3xl md:shadow-lift">
      <div className="px-5 pt-5 pb-3">
        <Logo to={home} inverse />
        <p className="mt-2 text-xs font-semibold uppercase tracking-wider text-slate-300">{areaLabel}</p>
      </div>
      {nav}
      <div className="border-t border-white/10 px-5 py-4">
        <LegalLinks inverse className="text-xs" />
      </div>
    </div>
  )

  return (
    <div className="relative isolate min-h-dvh md:flex">
      <Backdrop />
      <SkipLink />
      <aside className="hidden w-68 shrink-0 md:block">
        <div className="sticky top-0 h-dvh p-3 pr-0">{sidebar}</div>
      </aside>
      {open && (
        <div className="fixed inset-0 z-40 md:hidden">
          <div className="absolute inset-0 animate-fade bg-navy-950/50 backdrop-blur-xs" onClick={() => setOpen(false)} />
          <div
            ref={drawer}
            role="dialog"
            aria-modal="true"
            aria-label={navLabel}
            className="relative h-full w-68 animate-drawer shadow-lift"
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                e.stopPropagation()
                setOpen(false)
              }
            }}
          >
            {sidebar}
          </div>
        </div>
      )}
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="glass sticky top-0 z-30 flex h-14 items-center justify-between gap-3 px-4 max-md:border-x-0 max-md:border-t-0 md:top-3 md:mx-6 md:mt-3 md:rounded-2xl md:pr-3 md:pl-5">
          <button
            ref={menuButton}
            type="button"
            className={cn('flex size-11 items-center justify-center rounded-lg text-slate-700 hover:bg-white/70 md:hidden', focusRing)}
            aria-label={open ? t('common.closeMenu') : t('common.openMenu')}
            aria-expanded={open}
            onClick={() => setOpen((o) => !o)}
          >
            <MenuIcon className="size-6" />
          </button>
          {/* The day the figures are counted in: Rwanda's, wherever the reader is. */}
          <p className="hidden items-center gap-2 text-sm font-medium text-slate-600 md:flex">
            <CalendarDays aria-hidden="true" className="size-4 text-slate-500" />
            {formatDate(new Intl.DateTimeFormat('en-CA', { timeZone: 'Africa/Kigali' }).format(new Date()), i18n.resolvedLanguage ?? i18n.language)}
          </p>
          <div className="flex items-center gap-3">
            <LanguageSwitcher />
            <AccountMenu />
          </div>
        </header>
        <main id="main" tabIndex={-1} className="mx-auto w-full max-w-7xl flex-1 p-4 focus:outline-none md:p-6">
          {/* Keyed by page, so each one arrives with the same short rise. */}
          <div key={pathname} className="animate-rise">
            {children ?? <Outlet />}
          </div>
        </main>
      </div>
    </div>
  )
}
