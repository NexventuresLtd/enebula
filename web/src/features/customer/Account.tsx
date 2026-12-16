import { useState } from 'react'
import { Link } from 'react-router'
import { ChevronRight, KeyRound, LogOut } from 'lucide-react'
import { useTranslation } from './i18n'
import { focusRing } from '../../components/Button'
import { cn } from '../../lib/cn'
import { useAuth } from '../../app/auth.store'
import { useSignOut } from '../../app/session'
import { Button } from '../../components/Button'
import { Avatar } from '../../components/Avatar'
import { Cable } from '../../components/Cable'
import { Card, SectionHeader } from '../../components/Card'
import { IconTile } from '../../components/IconTile'
import { HistoryIcon, WalletIcon } from '../../components/icons'
import { LanguageSwitcher } from '../../components/LanguageSwitcher'
import { LegalLinks } from '../../components/LegalLinks'
import { PageHeader } from '../../components/PageHeader'
import { maskPhone } from '../../lib/format'
import { PasskeySettings } from '../auth/PasskeySettings'
import { PasswordForm } from '../auth/PasswordForm'
import { EmailSettings } from './EmailSettings'
import { VerifyBanner } from './AccountBanners'

/** The customer's account page: profile, language, legal pages, sign out. Task 23 extends it. */
export default function Account() {
  const { t } = useTranslation()
  const user = useAuth((s) => s.user)
  const signOut = useSignOut()
  const [saved, setSaved] = useState(false)
  if (!user) return null
  const rows: [string, string][] = [
    [t('account.name'), user.full_name || '—'],
    [t('account.phone'), user.phone ? maskPhone(user.phone) : '—'],
  ]
  if (user.role === 'customer') rows.push([t('account.phoneStatus'), user.phone_verified ? t('verify.verified') : t('verify.notVerified')])
  if (user.email) rows.push([t('account.email'), user.email])
  return (
    <>
      <PageHeader title={t('account.title')} />
      <VerifyBanner />
      <div className="grid items-start gap-5 xl:grid-cols-12">
        <div className="space-y-5 xl:sticky xl:top-24 xl:col-span-5">
          <section className="brand-panel relative animate-rise overflow-hidden rounded-tile p-6 text-white md:p-8">
            <Cable flowing={false} className="pointer-events-none absolute -right-16 -bottom-4 w-96 opacity-40" />
            <Avatar name={user.full_name || user.phone?.slice(-2) || ''} className="size-18 text-2xl" />
            <dl className="relative mt-6 divide-y divide-white/12">
              {rows.map(([k, v]) => (
                <div key={k} className="flex items-baseline justify-between gap-4 py-3">
                  <dt className="text-sm text-slate-200">{k}</dt>
                  <dd className="text-right font-semibold">{v}</dd>
                </div>
              ))}
            </dl>
          </section>
          <Card className="grid gap-5 sm:grid-cols-2">
            <div>
              <h2 className="mb-2 text-lg font-semibold text-navy-900">{t('lang.label')}</h2>
              <LanguageSwitcher />
            </div>
            <div>
              <h2 className="mb-2 text-lg font-semibold text-navy-900">{t('account.legal')}</h2>
              <LegalLinks />
            </div>
          </Card>
          <Button variant="outline" block onClick={() => void signOut()}>
            <LogOut aria-hidden="true" />
            {t('account.signOut')}
          </Button>
        </div>
        <div className="xl:col-span-7">
      <SectionHeader>{t('account.shortcuts')}</SectionHeader>
      <Card className="py-1">
        <ul className="divide-y divide-slate-200/70">
          {(
            [
              ['/wallet', 'account.walletLink', WalletIcon],
              ['/wallet/pin', 'account.pinLink', KeyRound],
              ['/history', 'account.historyLink', HistoryIcon],
            ] as const
          ).map(([to, key, icon]) => (
            <li key={to}>
              <Link to={to} className={cn('group flex min-h-14 items-center gap-3 rounded-lg text-sm font-semibold text-navy-900', focusRing)}>
                <IconTile icon={icon} size="sm" />
                <span className="flex-1 group-hover:underline">{t(key)}</span>
                <ChevronRight aria-hidden="true" className="size-4 text-slate-500 transition-transform duration-150 group-hover:translate-x-0.5" />
              </Link>
            </li>
          ))}
        </ul>
      </Card>
      <div className="mt-10">
      {user.role === 'customer' && (
        <section id="password" aria-labelledby="password-heading" className="scroll-mt-24">
          <SectionHeader>
            <span id="password-heading">{t('account.passwordSection')}</span>
          </SectionHeader>
          <Card>
            {saved && (
              <p role="status" className="mb-4 rounded-xl bg-brand-50 px-3 py-2.5 text-sm text-brand-900">
                {t('account.passwordSaved')}
              </p>
            )}
            <h3 className="mb-1 text-base font-semibold text-navy-900">{user.has_password ? t('account.passwordChangeTitle') : t('account.passwordSetTitle')}</h3>
            {!user.has_password && <p className="mb-4 text-sm text-slate-600">{t('account.passwordSetBody')}</p>}
            <div className={user.has_password ? 'mt-3' : undefined} onSubmitCapture={() => setSaved(false)}>
              <PasswordForm
                // A fresh form after every save (the account now has a password).
                key={user.has_password ? 'change' : 'set'}
                askCurrent={user.has_password}
                submitLabel={user.has_password ? t('account.passwordChangeTitle') : t('account.passwordSetButton')}
                onSaved={() => setSaved(true)}
              />
            </div>
          </Card>
        </section>
      )}
      </div>
      {user.role === 'customer' && <EmailSettings />}
      <PasskeySettings />
        </div>
      </div>
    </>
  )
}
