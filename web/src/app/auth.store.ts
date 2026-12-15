import { create } from 'zustand'
import type { Role } from './roles'

/** The signed-in user, as GET /auth/me and the session replies return it. */
export interface User {
  id: string
  role: Role
  org_id: string | null
  phone: string | null
  email: string | null
  full_name: string
  permissions: string[]
  /** The customer proved control of the number (a top-up from it); until then no charging session can start. */
  phone_verified: boolean
  /** A password is set (changing it then needs the current one). */
  has_password: boolean
  /** A temporary password is in use: every area sends the person to choose a new one first. */
  must_change_password: boolean
}

/** A session reply: POST /auth/otp/verify, /auth/staff/login, /auth/refresh. */
export interface SessionReply {
  access_token: string
  token_type?: string
  expires_in?: number
  user: User
}

/**
 * unknown: the start-up refresh has not answered yet.
 * unavailable: it could not be decided (network/5xx); the guards offer a retry
 * instead of sending people to sign-in.
 */
export type AuthStatus = 'unknown' | 'unavailable' | 'authenticated' | 'anonymous'

interface AuthState {
  /** Access token: memory only, never written to any storage. */
  accessToken: string | null
  user: User | null
  status: AuthStatus
  /**
   * Bumped by every sign-out. A refresh that started under an older
   * generation must drop its result, so signing out always wins.
   */
  generation: number
  setSession: (s: SessionReply) => void
  /** Replaces the signed-in user (after GET /auth/me) without touching the token. */
  setUser: (user: User) => void
  /** An API call answered 403 password_change_required: act as if /auth/me had said so. */
  requirePasswordChange: () => void
  clear: () => void
  /** API error code behind status "unavailable". */
  unavailableCode: string | null
  setStatus: (status: 'unknown' | 'unavailable', code?: string) => void
}

/**
 * Authentication state. Deliberately no `persist` middleware: the refresh
 * token lives in the HttpOnly `ebc_rt` cookie set by the API, and a reload
 * restores the session through POST /auth/refresh.
 */
export const useAuth = create<AuthState>()((set) => ({
  accessToken: null,
  user: null,
  status: 'unknown',
  generation: 0,
  unavailableCode: null,
  setSession: (s) => set({ accessToken: s.access_token, user: s.user, status: 'authenticated' }),
  setUser: (user) => set((st) => (st.status === 'authenticated' ? { user } : {})),
  requirePasswordChange: () => set((st) => (st.user && !st.user.must_change_password ? { user: { ...st.user, must_change_password: true } } : {})),
  clear: () => set((st) => ({ accessToken: null, user: null, status: 'anonymous', generation: st.generation + 1 })),
  setStatus: (status, code) => set({ status, unavailableCode: code ?? null }),
}))
