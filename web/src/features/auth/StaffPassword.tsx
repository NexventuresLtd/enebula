import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Card } from '../../components/Card'
import { PageHeader } from '../../components/PageHeader'
import { PasswordForm } from './PasswordForm'

/** /admin/password and /partner/password: a signed-in staff or partner account changes its own password. */
export default function StaffPassword() {
  const { t } = useTranslation()
  const [saved, setSaved] = useState(false)
  return (
    <div className="max-w-lg">
      <PageHeader title={t('account.changePassword')} subtitle={t('account.changePasswordHint')} />
      <Card className="sm:p-6">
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
    </div>
  )
}
