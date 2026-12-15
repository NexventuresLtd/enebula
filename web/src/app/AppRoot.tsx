import { useEffect } from 'react'
import { Navigate, Outlet, ScrollRestoration, useLocation, useNavigate } from 'react-router'
import { setSessionExpiredHandler } from '../lib/api'
import { bootstrapSession } from './session'
import { useAuth } from './auth.store'
import { areaForRole, signInPathFor } from './roles'

/** Where a person who must choose a new password is sent, and the pages they may still read. */
export const PASSWORD_CHANGE_PATH = '/password/change'
const READABLE_WHILE_CHANGING = /^\/(password\/change|terms|privacy)\/?$/

/**
 * Root of every route: restores the session from the refresh cookie once at
 * start-up, and sends the user to sign-in when the session ends.
 */
export function AppRoot() {
  const navigate = useNavigate()
  const location = useLocation()

  useEffect(() => {
    if (useAuth.getState().status !== 'unknown') return
    void bootstrapSession()
  }, [])

  useEffect(() => {
    setSessionExpiredHandler(({ role }) => {
      const area = role ? areaForRole(role) : 'customer'
      const next = encodeURIComponent(location.pathname + location.search)
      navigate(`${signInPathFor(area)}?expired=1&next=${next}`, { replace: true })
    })
  }, [navigate, location.pathname, location.search])

  // A temporary password is in use (sign-in said so, or any API call answered 403
  // password_change_required): every page but the change form and the legal texts
  // leads there first, and the form then continues to where the person was going.
  const mustChange = useAuth((s) => s.status === 'authenticated' && s.user?.must_change_password === true)
  if (mustChange && !READABLE_WHILE_CHANGING.test(location.pathname)) {
    const back = /^\/(staff\/)?signin\/?$/.test(location.pathname) ? '' : `?next=${encodeURIComponent(location.pathname + location.search)}`
    return <Navigate to={`${PASSWORD_CHANGE_PATH}${back}`} replace />
  }

  return (
    <>
      <Outlet />
      {/* A new page starts at its top; Back returns to where the reader was. */}
      <ScrollRestoration />
    </>
  )
}
