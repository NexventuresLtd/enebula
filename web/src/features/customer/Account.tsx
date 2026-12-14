import { useTranslation } from 'react-i18next'
import { useAuth } from '../../app/auth.store'
import { useSignOut } from '../../app/session'
import { Button } from '../../components/Button'
import { Card, SectionHeader } from '../../components/Card'
import { LanguageSwitcher } from '../../components/LanguageSwitcher'
import { LegalLinks } from '../../components/LegalLinks'
import { PageHeader } from '../../components/PageHeader'
import { maskPhone } from '../../lib/format'

/** The customer's account page: profile, language, legal pages, sign out. Task 23 extends it. */
export default function Account() {
  const { t } = useTranslation()
  const user = useAuth((s) => s.user)
  const signOut = useSignOut()
  if (!user) return null
  const rows: [string, string][] = [
    [t('account.name'), user.full_name || '—'],
    [t('account.phone'), user.phone ? maskPhone(user.phone) : '—'],
  ]
  if (user.email) rows.push([t('account.email'), user.email])
  return (
    <>
      <PageHeader title={t('account.title')} />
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
