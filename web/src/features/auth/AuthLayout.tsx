import type { ReactNode } from 'react'
import { Link } from 'react-router'
import { Trans, useTranslation } from 'react-i18next'
import { Activity, ChartNoAxesCombined, MapPinned, PlugZap, Siren, Wallet } from 'lucide-react'
import { Backdrop } from '../../components/Backdrop'
import { Cable } from '../../components/Cable'
import { Card } from '../../components/Card'
import { IconTile } from '../../components/IconTile'
import { LanguageSwitcher } from '../../components/LanguageSwitcher'
import { LegalLinks } from '../../components/LegalLinks'
import { Logo } from '../../components/Logo'
import { SkipLink } from '../../components/SkipLink'

const HERO = {
  customer: { title: 'auth.hero.customerTitle', points: [[MapPinned, 'auth.hero.customer1'], [Wallet, 'auth.hero.customer2'], [Activity, 'auth.hero.customer3']] },
  staff: { title: 'auth.hero.staffTitle', points: [[PlugZap, 'auth.hero.staff1'], [ChartNoAxesCombined, 'auth.hero.staff2'], [Siren, 'auth.hero.staff3']] },
} as const

/** Sign-in card with the legal notice and links; on wide screens a brand panel says what the app is for. */
export function AuthLayout({ title, subtitle, notice, children, footer, hero = 'customer' }: { title: string; subtitle?: string; notice?: ReactNode; children: ReactNode; footer?: ReactNode; hero?: keyof typeof HERO }) {
  const { t } = useTranslation()
  const link = 'font-semibold text-brand-800 underline underline-offset-2'
  return (
    <div className="relative isolate min-h-dvh lg:grid lg:grid-cols-[1.05fr_1fr]">
      <Backdrop />
      <SkipLink />
      <aside className="brand-panel m-4 mr-0 hidden flex-col justify-between gap-10 rounded-3xl p-12 text-white shadow-lift lg:flex">
        <Cable className="w-full max-w-md" />
        <div>
          <p className="max-w-lg animate-rise text-4xl leading-tight font-bold tracking-tight text-balance xl:text-5xl">{t(HERO[hero].title)}</p>
          <ul className="stagger mt-10 space-y-5">
            {HERO[hero].points.map(([Icon, key]) => (
              <li key={key} className="flex items-center gap-4 text-lg text-slate-100">
                <IconTile icon={Icon} tone="inverse" />
                {t(key)}
              </li>
            ))}
          </ul>
        </div>
        <p className="text-sm text-slate-300">Enebula · Rwanda</p>
      </aside>
      <div className="flex min-h-dvh flex-col">
        <header className="mx-auto flex h-16 w-full max-w-md items-center justify-between px-4">
          <Logo />
          <LanguageSwitcher />
        </header>
        <main id="main" tabIndex={-1} className="mx-auto flex w-full max-w-md flex-1 flex-col px-4 pt-6 pb-10 focus:outline-none lg:justify-center lg:pt-0">
          <div className="animate-rise">
            {notice}
            <Card className="rounded-3xl p-6 shadow-lift sm:p-8">
              <h1 className="text-2xl font-bold tracking-tight text-navy-900">{title}</h1>
              {subtitle && <p className="mt-1 mb-5 text-sm text-slate-600">{subtitle}</p>}
              {children}
              <p className="mt-5 text-xs leading-5 text-slate-600">
                <Trans i18nKey="auth.legalNotice" components={{ terms: <Link to="/terms" className={link} />, privacy: <Link to="/privacy" className={link} /> }} />
              </p>
            </Card>
            {footer && <div className="mt-4 text-center text-sm">{footer}</div>}
          </div>
        </main>
        <footer className="mx-auto w-full max-w-md px-4 pb-6">
          <LegalLinks className="justify-center" />
          <p className="sr-only">{t('app.name')}</p>
        </footer>
      </div>
    </div>
  )
}
