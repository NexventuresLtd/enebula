import { useState } from 'react'
import { Link } from 'react-router'
import { useTranslation } from './i18n'
import { focusRing } from '../../components/Button'
import { cn } from '../../lib/cn'
import { useAuth } from '../../app/auth.store'
import { useSignOut } from '../../app/session'
import { Button } from '../../components/Button'
import { Card, SectionHeader } from '../../components/Card'
import { LanguageSwitcher } from '../../components/LanguageSwitcher'
import { LegalLinks } from '../../components/LegalLinks'
import { PageHeader } from '../../components/PageHeader'
import { maskPhone } from '../../lib/format'
import { PasswordForm } from '../auth/PasswordForm'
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
      <Card>
        <dl className="divide-y divide-slate-100">
          {rows.map(([k, v]) => (
            <div key={k} className="flex items-baseline justify-between gap-4 py-2">
              <dt className="text-sm text-slate-500">{k}</dt>
              <dd className="text-sm font-semibold text-slate-900">{v}</dd>
            </div>
          ))}
        </dl>
      </Card>
      {user.role === 'customer' && (
        <section id="password" aria-labelledby="password-heading" className="scroll-mt-20">
          <SectionHeader>
            <span id="password-heading">{t('account.passwordSection')}</span>
          </SectionHeader>
          <Card>
            {saved && (
              <p role="status" className="mb-4 rounded-lg bg-brand-50 px-3 py-2.5 text-sm text-brand-900">
                {t('account.passwordSaved')}
              </p>
            )}
            <h3 className="mb-1 text-base font-semibold text-navy-900">{user.has_password ? t('account.passwordChangeTitle') : t('account.passwordSetTitle')}</h3>
            {!user.has_password && <p className="mb-4 text-sm text-slate-600">{t('account.passwordSetBody')}</p>}
            <div className={user.has_password ? 'mt-3' : undefined}>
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
      <SectionHeader>{t('account.shortcuts')}</SectionHeader>
      <Card className="py-1">
        <ul className="divide-y divide-slate-100">
          {(
            [
              ['/wallet', 'account.walletLink'],
              ['/wallet/pin', 'account.pinLink'],
              ['/history', 'account.historyLink'],
            ] as const
          ).map(([to, key]) => (
            <li key={to}>
              <Link to={to} className={cn('flex min-h-11 items-center rounded text-sm font-semibold text-brand-700 hover:underline', focusRing)}>
                {t(key)}
              </Link>
            </li>
          ))}
        </ul>
      </Card>
      <SectionHeader>{t('lang.label')}</SectionHeader>
      <Card>
        <LanguageSwitcher />
      </Card>
      <SectionHeader>{t('account.legal')}</SectionHeader>
      <Card>
        <LegalLinks />
      </Card>
      <div className="mt-6">
        <Button variant="outline" block onClick={() => void signOut()}>
          {t('account.signOut')}
        </Button>
      </div>
    </>
  )
}
