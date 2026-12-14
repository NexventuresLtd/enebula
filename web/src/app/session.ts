import { useCallback } from 'react'
import { useNavigate } from 'react-router'
import { logout, refreshSessionDetailed } from '../lib/api'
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

/**
 * Start-up (and Retry): restore the session from the refresh cookie.
 * Accepted → signed in; refused (401/403) → anonymous; no answer (network,
 * 5xx, 429) → "unavailable", which the guards show with a Retry button
 * instead of sending the user to sign-in.
 */
export async function bootstrapSession(): Promise<void> {
  useAuth.getState().setStatus('unknown')
  const { outcome, error } = await refreshSessionDetailed()
  const st = useAuth.getState()
  if (outcome === 'ok' || st.status !== 'unknown') return
  if (outcome === 'unavailable') st.setStatus('unavailable', error?.code ?? 'network_error')
  else st.clear()
}
