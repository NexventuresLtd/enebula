import { useEffect, useRef, useState, type ReactNode } from 'react'
import { NavLink, Outlet } from 'react-router'
import { useTranslation } from 'react-i18next'
import { cn } from '../lib/cn'
import { AccountMenu } from './AccountMenu'
import { focusRing } from './Button'
import { MenuIcon } from './icons'
import { LanguageSwitcher } from './LanguageSwitcher'
import { LegalLinks } from './LegalLinks'
import { Logo } from './Logo'
import { SkipLink } from './SkipLink'

export interface SidebarItem {
  to: string
  labelKey: string
  end?: boolean
  /** A count of open items beside the label; nothing when 0 or unknown. */
  badge?: number
}

/** Sidebar frame shared by the admin console and the partner portal. */
export function SidebarShell({ home, areaLabel, navLabel, items, children }: { home: string; areaLabel: string; navLabel: string; items: SidebarItem[]; children?: ReactNode }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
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
                  'flex min-h-11 items-center rounded-lg px-3 py-2 text-sm font-medium',
                  isActive ? 'bg-navy-700 text-white' : 'text-slate-300 hover:bg-navy-800 hover:text-white',
                  focusRing,
                  'focus-visible:ring-offset-navy-900',
                )
              }
            >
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
    <div className="flex h-full flex-col bg-navy-900">
      <div className="px-5 pt-5 pb-3">
        <Logo to={home} inverse />
        <p className="mt-2 text-xs font-semibold uppercase tracking-wider text-slate-400">{areaLabel}</p>
      </div>
      {nav}
      <div className="border-t border-navy-800 px-5 py-4">
        <LegalLinks inverse className="text-xs" />
      </div>
    </div>
  )

  return (
    <div className="min-h-dvh bg-slate-50 md:flex">
      <SkipLink />
      <aside className="hidden w-64 shrink-0 md:block">
        <div className="sticky top-0 h-dvh">{sidebar}</div>
      </aside>
      {open && (
        <div className="fixed inset-0 z-40 md:hidden">
          <div className="absolute inset-0 bg-navy-950/50" onClick={() => setOpen(false)} />
          <div
            ref={drawer}
            role="dialog"
            aria-modal="true"
            aria-label={navLabel}
            className="relative h-full w-64"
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
        <header className="sticky top-0 z-30 flex h-14 items-center justify-between gap-3 border-b border-slate-200 bg-white px-4 md:justify-end md:px-6">
          <button
            ref={menuButton}
            type="button"
            className={cn('flex size-11 items-center justify-center rounded-lg text-slate-700 md:hidden', focusRing)}
            aria-label={open ? t('common.closeMenu') : t('common.openMenu')}
            aria-expanded={open}
            onClick={() => setOpen((o) => !o)}
          >
            <MenuIcon className="size-6" />
          </button>
          <div className="flex items-center gap-3">
            <LanguageSwitcher />
            <AccountMenu />
          </div>
        </header>
        <main id="main" tabIndex={-1} className="mx-auto w-full max-w-7xl flex-1 p-4 focus:outline-none md:p-6">
          {children ?? <Outlet />}
        </main>
      </div>
    </div>
  )
}
