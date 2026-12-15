import { useEffect, useRef, useState, type ComponentType, type ReactNode } from 'react'
import { NavLink, Outlet, useLocation } from 'react-router'
import { useTranslation } from 'react-i18next'
import { PanelLeftClose, PanelLeftOpen } from 'lucide-react'
import { cn } from '../lib/cn'
import { formatDate } from '../lib/format'
import { useScroll } from '../lib/motion'
import { AccountMenu } from './AccountMenu'
import { Backdrop } from './Backdrop'
import { focusRing } from './Button'
import { MenuIcon } from './icons'
import { LanguageSwitcher } from './LanguageSwitcher'
import { LegalLinks } from './LegalLinks'
import { PoweredBy } from './PoweredBy'
import { Logo } from './Logo'
import { QuickFind } from './QuickFind'
import { ScrollTop } from './ScrollTop'
import { SkipLink } from './SkipLink'

export interface SidebarItem {
  to: string
  labelKey: string
  icon: ComponentType<{ className?: string }>
  end?: boolean
  /** A count of open items beside the label; nothing when 0 or unknown. */
  badge?: number
}

const SLIM_KEY = 'ebc.nav.slim'

/** The sidebar's saved width; without a choice it is slim on a tablet. */
function storedSlim(): boolean {
  try {
    const v = localStorage.getItem(SLIM_KEY)
    if (v !== null) return v === '1'
  } catch {
    // Storage blocked: use the screen's width.
  }
  return typeof window.matchMedia === 'function' && window.matchMedia('(max-width: 1100px)').matches
}

/**
 * Frame shared by the admin console and the partner portal: one white rounded
 * sheet on the mint ground, with the menu on the left and the page on a grey
 * canvas. The page itself scrolls; the menu and the top bar stay.
 */
export function SidebarShell({ home, areaLabel, navLabel, items, findCustomers = false, children }: { home: string; areaLabel: string; navLabel: string; items: SidebarItem[]; findCustomers?: boolean; children?: ReactNode }) {
  const { t, i18n } = useTranslation()
  const [open, setOpen] = useState(false)
  const [slimChoice, setSlim] = useState(storedSlim)
  const scrolled = useScroll()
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

  const toggleSlim = () =>
    setSlim((v) => {
      try {
        localStorage.setItem(SLIM_KEY, v ? '0' : '1')
      } catch {
        // Not saved: the choice lasts until the page is closed.
      }
      return !v
    })

  const menu = (slim: boolean) => (
    <div className="flex h-full flex-col bg-white">
      <div className={cn('pt-5 pb-2', slim ? 'flex justify-center' : 'px-4')}>
        <Logo to={home} mark={slim} />
        {!slim && <p className="mt-1.5 text-xs font-medium text-slate-600">{areaLabel}</p>}
      </div>
      <nav aria-label={navLabel} className="flex-1 overflow-y-auto px-3 py-4">
        <ul className="space-y-1.5">
          {items.map((it) => (
            <li key={it.to} className={slim ? 'flex justify-center' : undefined}>
              <NavLink
                to={it.to}
                end={it.end}
                title={slim ? t(it.labelKey) : undefined}
                onClick={() => setOpen(false)}
                className={({ isActive }) =>
                  cn(
                    'group relative flex min-h-12 items-center rounded-full text-[0.9375rem] font-medium transition-colors duration-200',
                    slim ? 'size-12 justify-center' : 'gap-3 px-4',
                    isActive ? 'bg-navy-900 text-white shadow-brand' : 'text-slate-700 hover:bg-canvas hover:text-navy-900',
                    focusRing,
                  )
                }
              >
                <it.icon aria-hidden="true" className="size-5 shrink-0 transition-transform duration-300 ease-out-soft group-hover:scale-112 group-hover:-rotate-6" />
                <span className={slim ? 'sr-only' : undefined}>{t(it.labelKey)}</span>
                {!!it.badge && (
                  <>
                    {' '}
                    <span className={cn('tabular rounded-full bg-danger-700 text-xs font-semibold text-white', slim ? 'absolute -top-0.5 -right-0.5 px-1.5 py-px' : 'ml-auto px-2 py-0.5')}>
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
      <div className={slim ? 'pb-1' : 'px-5 pb-3'}>
        <LegalLinks icons={slim} className="text-xs" />
      </div>
    </div>
  )

  return (
    <div className="relative isolate min-h-dvh md:p-3 lg:p-4">
      <Backdrop />
      <SkipLink />
      <div className="min-h-dvh bg-canvas md:flex md:min-h-[calc(100dvh-1.5rem)] md:rounded-[2.25rem] md:bg-white md:p-2.5 md:shadow-lift lg:min-h-[calc(100dvh-2rem)]">
        <aside className={cn('hidden shrink-0 transition-[width] duration-300 ease-out-soft md:block', slimChoice ? 'w-20' : 'w-62')}>
          <div className="sticky top-2.5 flex h-[calc(100dvh-2.75rem)] flex-col overflow-hidden lg:h-[calc(100dvh-3.25rem)]">
            <div className="min-h-0 flex-1">{menu(slimChoice)}</div>
            <button
              type="button"
              onClick={toggleSlim}
              aria-label={slimChoice ? t('nav.expand') : t('nav.collapse')}
              title={slimChoice ? t('nav.expand') : t('nav.collapse')}
              className={cn('m-3 mt-1 flex size-11 items-center justify-center rounded-full text-slate-600 transition-colors hover:bg-canvas hover:text-navy-900', slimChoice && 'mx-auto', focusRing)}
            >
              {slimChoice ? <PanelLeftOpen aria-hidden="true" className="size-5" /> : <PanelLeftClose aria-hidden="true" className="size-5" />}
            </button>
          </div>
        </aside>
        {open && (
          <div className="fixed inset-0 z-40 md:hidden">
            <div className="absolute inset-0 animate-fade bg-navy-950/50 backdrop-blur-xs" onClick={() => setOpen(false)} />
            <div
              ref={drawer}
              role="dialog"
              aria-modal="true"
              aria-label={navLabel}
              className="relative h-full w-72 animate-drawer overflow-hidden rounded-r-[2rem] shadow-lift"
              onKeyDown={(e) => {
                if (e.key === 'Escape') {
                  e.stopPropagation()
                  setOpen(false)
                }
              }}
            >
              {menu(false)}
            </div>
          </div>
        )}
        <div className="flex min-w-0 flex-1 flex-col bg-canvas md:rounded-[1.75rem]">
          {/* Clear at the top of the page; a floating glass bar once the page moves under it. */}
          <header
            className={cn(
              'page-width sticky top-2 z-30 mt-2 flex h-16 items-center gap-3 rounded-full border border-transparent transition-[background-color,box-shadow,padding,border-color] duration-300 md:top-3 md:mt-4',
              scrolled && 'glass px-3 md:px-4',
            )}
          >
            <button
              ref={menuButton}
              type="button"
              className={cn('flex size-11 shrink-0 items-center justify-center rounded-full bg-white text-navy-900 shadow-xs md:hidden', focusRing)}
              aria-label={open ? t('common.closeMenu') : t('common.openMenu')}
              aria-expanded={open}
              onClick={() => setOpen((o) => !o)}
            >
              <MenuIcon className="size-6" />
            </button>
            <QuickFind items={items} customers={findCustomers} />
            <div className="ml-auto flex items-center gap-3">
              {/* The day the figures are counted in: Rwanda's, wherever the reader is. */}
              <p className="hidden text-sm font-medium whitespace-nowrap text-slate-600 xl:block">
                {formatDate(new Intl.DateTimeFormat('en-CA', { timeZone: 'Africa/Kigali' }).format(new Date()), i18n.resolvedLanguage ?? i18n.language)}
              </p>
              <LanguageSwitcher />
              <AccountMenu />
            </div>
          </header>
          <main id="main" tabIndex={-1} className="page-width flex-1 pt-6 pb-16 focus:outline-none md:pt-9">
            <div key={pathname} className="animate-fade">
              {children ?? <Outlet />}
            </div>
          </main>
          <PoweredBy className="page-width pb-6" />
        </div>
      </div>
      <ScrollTop show={scrolled} className="right-5 bottom-5 md:right-9 md:bottom-9" />
    </div>
  )
}
