import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { KeyRound } from 'lucide-react'
import { Cable } from '../../components/Cable'
import { Card } from '../../components/Card'
import { PageHeader } from '../../components/PageHeader'
import { PasskeySettings } from './PasskeySettings'
import { PasswordForm } from './PasswordForm'

/** /admin/password and /partner/password: a signed-in staff or partner account changes its own password. */
export default function StaffPassword() {
  const { t } = useTranslation()
  const [saved, setSaved] = useState(false)
  return (
    <>
      <PageHeader title={t('account.changePassword')} />
      <div className="grid gap-4 xl:grid-cols-12 xl:gap-5">
      <Card className="animate-rise xl:col-span-7">
        {saved && (
          <p role="status" className="mb-4 animate-pop rounded-xl bg-brand-50 px-3 py-2.5 text-sm font-medium text-brand-900">
            {t('account.changePasswordDone')}
          </p>
        )}
        {/* A new attempt takes the old "saved" message away. */}
        <div onSubmitCapture={() => setSaved(false)}>
          <PasswordForm askCurrent onSaved={() => setSaved(true)} />
        </div>
      </Card>
        <section className="brand-panel relative flex min-h-64 animate-rise flex-col overflow-hidden rounded-tile p-6 text-white md:p-8 xl:col-span-5">
          <span aria-hidden="true" className="inline-flex size-14 items-center justify-center rounded-full bg-mint text-navy-900">
            <KeyRound className="size-6" />
          </span>
          <p className="mt-5 font-display text-2xl leading-snug font-semibold">{t('account.changePasswordHint')}</p>
          <Cable className="pointer-events-none absolute -right-10 -bottom-3 w-96 max-w-full opacity-70" />
        </section>
      </div>
      <PasskeySettings />
    </>
  )
}
