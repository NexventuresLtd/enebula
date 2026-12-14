import { useEffect } from 'react'
import { Outlet, useLocation, useNavigate } from 'react-router'
import { setSessionExpiredHandler } from '../lib/api'
import { bootstrapSession } from './session'
import { useAuth } from './auth.store'
import { areaForRole, signInPathFor } from './roles'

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

  return <Outlet />
}
