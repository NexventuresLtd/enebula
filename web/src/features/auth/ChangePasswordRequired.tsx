import { Navigate, useNavigate, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { LoadingBlock } from '../../components/Skeleton'
import { useAuth } from '../../app/auth.store'
import { areaForRole, homeFor } from '../../app/roles'
import { safeNext } from '../../lib/auth'
import { AuthLayout } from './AuthLayout'
import { PasswordForm } from './PasswordForm'

/**
 * /password/change: the full-screen "choose a new password" step for an account that uses a
 * temporary password (set by support after an identity check). Every other page leads here
 * until the password is changed (AppRoot); afterwards the person continues to where they were
 * going (`?next=`, same-app paths only).
 */
export default function ChangePasswordRequired() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [params] = useSearchParams()
  const status = useAuth((s) => s.status)
  const user = useAuth((s) => s.user)
  const target = safeNext(params.get('next')) ?? (user ? homeFor(user.role) : '/')

  if (status === 'unknown') return <LoadingBlock lines={3} className="p-6" />
  if (status !== 'authenticated' || !user) return <Navigate to={`/signin?next=${encodeURIComponent(target)}`} replace />
  // Nothing to change (the password was changed already, or this page was opened by hand).
  if (!user.must_change_password) return <Navigate to={target} replace />

  return (
    <AuthLayout hero={areaForRole(user.role) === 'customer' ? 'customer' : 'staff'} title={t('auth.mustChangeTitle')} subtitle={t('auth.mustChangeSubtitle')}>
      <PasswordForm askCurrent currentLabel={t('auth.temporaryPasswordLabel')} onSaved={() => navigate(target, { replace: true })} />
    </AuthLayout>
  )
}
