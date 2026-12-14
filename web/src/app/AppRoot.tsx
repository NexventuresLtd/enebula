import { useEffect } from 'react'
import { Outlet, useLocation, useNavigate } from 'react-router'
import { refreshSession, setSessionExpiredHandler } from '../lib/api'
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
    void refreshSession().then((ok) => {
      if (!ok && useAuth.getState().status === 'unknown') useAuth.getState().clear()
    })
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
