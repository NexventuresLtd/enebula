import type { ReactNode } from 'react'
import { Navigate, Outlet, useLocation, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { Backdrop } from '../components/Backdrop'
import { Button, ButtonLink } from '../components/Button'
import { ErrorState } from '../components/ErrorState'
import { Spinner } from '../components/Spinner'
import { logout } from '../lib/api'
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
export function RequireArea({ area, others }: { area: Area; others?: 'view' | 'explain' }) {
  const { status, user } = useAuth()
  const location = useLocation()
  if (status === 'unknown') return <SessionPending />
  // Customer routes sit inside CustomerShell's <main>; admin/partner do not.
  if (status === 'unavailable') return <SessionUnavailable standalone={area !== 'customer'} />
  if (status !== 'authenticated' || !user) {
    const next = encodeURIComponent(location.pathname + location.search)
    return <Navigate to={`${signInPathFor(area)}?next=${next}`} replace />
  }
  if (areaForRole(user.role) !== area) {
    // Someone who pressed "Charge" must not land on a dashboard without a word.
    if (others === 'view') return <Outlet />
    if (others === 'explain') return <CustomerAccountNeeded />
    return <Navigate to={homeFor(user.role)} replace />
  }
  return <Outlet />
}

/** Charging is paid from a customer's wallet: a staff or partner account is offered the switch. */
function CustomerAccountNeeded() {
  const { t } = useTranslation()
  const user = useAuth((s) => s.user)
  return (
    <div className="glass-card mx-auto mt-6 max-w-xl rounded-tile p-6 text-center md:p-8">
      <h1 className="text-2xl font-semibold tracking-tight text-navy-900">{t('switchAccount.title')}</h1>
      <p className="mt-2 text-slate-600">{t('switchAccount.body', { account: user?.email ?? user?.phone ?? '' })}</p>
      <div className="mt-5 flex flex-wrap justify-center gap-2">
        {/* Signing out here: the guard then asks for sign-in and brings the person back to this page. */}
        <Button onClick={() => void logout()}>{t('switchAccount.signIn')}</Button>
        <ButtonLink to="/" variant="outline">
          {t('switchAccount.back')}
        </ButtonLink>
      </div>
    </div>
  )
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
