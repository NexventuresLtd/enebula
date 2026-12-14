import type { ReactNode } from 'react'
import { Link } from 'react-router'
import { Trans, useTranslation } from 'react-i18next'
import { Card } from '../../components/Card'
import { LanguageSwitcher } from '../../components/LanguageSwitcher'
import { LegalLinks } from '../../components/LegalLinks'
import { Logo } from '../../components/Logo'
import { SkipLink } from '../../components/SkipLink'

/** Centered sign-in card with the legal notice and links underneath. */
export function AuthLayout({ title, subtitle, notice, children, footer }: { title: string; subtitle?: string; notice?: ReactNode; children: ReactNode; footer?: ReactNode }) {
  const { t } = useTranslation()
  const link = 'font-semibold text-brand-700 underline underline-offset-2'
  return (
    <div className="flex min-h-dvh flex-col bg-slate-50">
      <SkipLink />
      <header className="mx-auto flex h-14 w-full max-w-md items-center justify-between px-4">
        <Logo />
        <LanguageSwitcher />
      </header>
      <main id="main" tabIndex={-1} className="mx-auto w-full max-w-md flex-1 px-4 pt-6 pb-10 focus:outline-none">
        {notice}
        <Card>
          <h1 className="text-2xl font-bold tracking-tight text-navy-900">{title}</h1>
          {subtitle && <p className="mt-1 mb-5 text-sm text-slate-600">{subtitle}</p>}
          {children}
          <p className="mt-5 text-xs leading-5 text-slate-500">
            <Trans i18nKey="auth.legalNotice" components={{ terms: <Link to="/terms" className={link} />, privacy: <Link to="/privacy" className={link} /> }} />
          </p>
        </Card>
        {footer && <div className="mt-4 text-center text-sm">{footer}</div>}
      </main>
      <footer className="mx-auto w-full max-w-md px-4 pb-6">
        <LegalLinks className="justify-center" />
        <p className="sr-only">{t('app.name')}</p>
      </footer>
    </div>
  )
}
