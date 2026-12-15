import type { ReactNode } from 'react'
import { Navigate, Outlet, useLocation, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { Backdrop } from '../components/Backdrop'
import { ErrorState } from '../components/ErrorState'
import { Spinner } from '../components/Spinner'
import { safeNext } from '../lib/auth'
import { bootstrapSession } from './session'
import { useAuth } from './auth.store'
import { areaForRole, homeFor, signInPathFor, type Area } from './roles'

/** Shown while the start-up refresh decides whether someone is signed in. */
export function SessionPending() {
  const { t } = useTranslation()
  return (
    <div role="status" className="flex min-h-dvh items-center justify-center text-brand-800">
      <Spinner className="size-8" />
      <span className="sr-only">{t('common.loading')}</span>
    </div>
  )
}

/**
 * The start-up refresh got no answer (offline, 5xx): say so and offer a retry
 * rather than sending a possibly signed-in user to the sign-in page.
 */
export function SessionUnavailable({ standalone }: { standalone?: boolean }) {
  const { t } = useTranslation()
  const code = useAuth((s) => s.unavailableCode) ?? 'network_error'
  // The refresh endpoint's own codes (e.g. temporarily_unavailable) speak about
  // SMS codes, so only two messages are used here.
  const title = code === 'network_error' ? t('errors.network_error') : t('errors.internal_error')
  const body = <ErrorState title={title} onRetry={() => void bootstrapSession()} />
  if (!standalone) return body
  return (
    <main id="main" className="relative isolate mx-auto flex min-h-dvh max-w-md flex-col justify-center p-6">
      <Backdrop />
      {body}
    </main>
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
  // Customer routes sit inside CustomerShell's <main>; admin/partner do not.
  if (status === 'unavailable') return <SessionUnavailable standalone={area !== 'customer'} />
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
  if (status === 'unavailable') return <SessionUnavailable standalone />
  if (status === 'authenticated' && user) {
    const next = safeNext(params.get('next'))
    const target = next && next.startsWith(homeFor(user.role)) ? next : homeFor(user.role)
    return <Navigate to={target} replace />
  }
  return <Outlet />
}
