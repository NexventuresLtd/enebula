import { useCallback } from 'react'
import { useNavigate } from 'react-router'
import { logout } from '../lib/api'
import { useAuth } from './auth.store'
import { areaForRole, signInPathFor } from './roles'

/** Signs out on the server and locally, then goes to the right sign-in page. */
export function useSignOut() {
  const navigate = useNavigate()
  return useCallback(async () => {
    const role = useAuth.getState().user?.role
    await logout()
    navigate(role ? signInPathFor(areaForRole(role)) : '/signin', { replace: true })
  }, [navigate])
}
