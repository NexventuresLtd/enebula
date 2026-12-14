import type { ReactNode } from 'react'
import { Navigate, Outlet, useLocation, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { ErrorState } from '../components/ErrorState'
import { Spinner } from '../components/Spinner'
import { safeNext } from '../lib/auth'
import { useAuth } from './auth.store'
import { areaForRole, homeFor, signInPathFor, type Area } from './roles'

/** Shown while the start-up refresh decides whether someone is signed in. */
export function SessionPending() {
  const { t } = useTranslation()
  return (
    <div role="status" className="flex min-h-dvh items-center justify-center text-brand-700">
      <Spinner className="size-8" />
      <span className="sr-only">{t('common.loading')}</span>
    </div>
  )
}

/**
 * Lets only signed-in users of `area` through. Anonymous visitors go to the
 * area's sign-in page with a return path; users of another area go home.
 */
export function RequireArea({ area }: { area: Area }) {
  const { status, user } = useAuth()
  const location = useLocation()
  if (status === 'unknown') return <SessionPending />
  if (status !== 'authenticated' || !user) {
    const next = encodeURIComponent(location.pathname + location.search)
    return <Navigate to={`${signInPathFor(area)}?next=${next}`} replace />
  }
  if (areaForRole(user.role) !== area) return <Navigate to={homeFor(user.role)} replace />
  return <Outlet />
}

/** Inside the admin area: needs one permission, else a "no access" message. */
export function RequirePermission({ permission, children }: { permission: string; children: ReactNode }) {
  const { t } = useTranslation()
  const permissions = useAuth((s) => s.user?.permissions ?? [])
  if (!permissions.includes(permission)) return <ErrorState title={t('errors.forbidden')} />
  return <>{children}</>
}

/** Sign-in pages: a signed-in user is sent on (to ?next= or home). */
export function PublicOnly() {
  const { status, user } = useAuth()
  const [params] = useSearchParams()
  if (status === 'unknown') return <SessionPending />
  if (status === 'authenticated' && user) {
    const next = safeNext(params.get('next'))
    const target = next && next.startsWith(homeFor(user.role)) ? next : homeFor(user.role)
    return <Navigate to={target} replace />
  }
  return <Outlet />
}
