import type { ReactNode } from 'react'
import { Link } from 'react-router'
import { Trans, useTranslation } from 'react-i18next'
import { Activity, ChartNoAxesCombined, MapPinned, PlugZap, Siren, Wallet } from 'lucide-react'
import { Backdrop } from '../../components/Backdrop'
import { Cable } from '../../components/Cable'
import { LanguageSwitcher } from '../../components/LanguageSwitcher'
import { LegalLinks } from '../../components/LegalLinks'
import { Logo } from '../../components/Logo'
import { PoweredBy } from '../../components/PoweredBy'
import { SkipLink } from '../../components/SkipLink'
import { cn } from '../../lib/cn'
import { HeroSlides } from './HeroSlides'

const HERO = {
  customer: { title: 'auth.hero.customerTitle', points: [[MapPinned, 'auth.hero.customer1'], [Wallet, 'auth.hero.customer2'], [Activity, 'auth.hero.customer3']] },
  staff: { title: 'auth.hero.staffTitle', points: [[PlugZap, 'auth.hero.staff1'], [ChartNoAxesCombined, 'auth.hero.staff2'], [Siren, 'auth.hero.staff3']] },
} as const

const TINTS = ['bg-mint', 'bg-butter', 'bg-lilac']

/** Sign-in card with the legal notice and links; on wide screens a brand panel says what the app is for. */
export function AuthLayout({ title, subtitle, notice, children, footer, hero = 'customer' }: { title: string; subtitle?: string; notice?: ReactNode; children: ReactNode; footer?: ReactNode; hero?: keyof typeof HERO }) {
  const { t } = useTranslation()
  const link = 'font-semibold text-brand-800 underline underline-offset-2'
  return (
    <div className="relative isolate flex min-h-dvh items-center py-4 md:py-6">
      <Backdrop />
      <SkipLink />
      {/* One sheet: the form on the left, what the app does on the right. */}
      <div className="page-width grid min-h-[calc(100dvh-3rem)] rounded-[2.25rem] bg-white p-2.5 shadow-lift lg:grid-cols-2">
        <div className="flex min-h-full flex-col px-4 sm:px-8">
          <header className="flex h-18 items-center justify-between gap-3">
            <Logo />
            <LanguageSwitcher />
          </header>
          <main id="main" tabIndex={-1} className="mx-auto flex w-full max-w-md flex-1 flex-col justify-center py-8 focus:outline-none">
            <div className="animate-rise">
              {notice}
              <h1 className="text-4xl font-semibold tracking-tight text-balance text-navy-900 md:text-5xl">{title}</h1>
              {subtitle && <p className="mt-2 text-slate-600">{subtitle}</p>}
              <div className="mt-7">{children}</div>
              <p className="mt-5 text-xs leading-5 text-slate-600">
                <Trans i18nKey="auth.legalNotice" components={{ terms: <Link to="/terms" className={link} />, privacy: <Link to="/privacy" className={link} /> }} />
              </p>
              {footer && <div className="mt-4 text-sm">{footer}</div>}
            </div>
          </main>
          <footer className="pb-5">
            <LegalLinks className="justify-center" />
            <PoweredBy className="mt-2" />
            <p className="sr-only">{t('app.name')}</p>
          </footer>
        </div>
        <aside className="brand-panel relative isolate hidden flex-col justify-between gap-8 overflow-hidden rounded-[1.75rem] p-10 text-white lg:flex xl:p-14">
          <HeroSlides />
          <p className="animate-rise font-display text-5xl leading-[1.08] font-semibold tracking-tight text-balance xl:text-6xl">{t(HERO[hero].title)}</p>
          <Cable className="-mx-14 w-[calc(100%+7rem)]" />
          <ul className="stagger grid gap-3">
            {HERO[hero].points.map(([Icon, key], i) => (
              <li key={key} className={cn('flex items-center gap-4 rounded-3xl p-4 font-medium text-navy-900 transition-transform duration-300 ease-out-soft hover:translate-x-2', TINTS[i])}>
                <span aria-hidden="true" className="inline-flex size-12 shrink-0 items-center justify-center rounded-full bg-white">
                  <Icon className="size-5" />
                </span>
                {t(key)}
              </li>
            ))}
          </ul>
        </aside>
      </div>
    </div>
  )
}
