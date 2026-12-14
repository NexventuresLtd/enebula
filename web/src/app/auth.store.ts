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
}

/** A session reply: POST /auth/otp/verify, /auth/staff/login, /auth/refresh. */
export interface SessionReply {
  access_token: string
  token_type?: string
  expires_in?: number
  user: User
}

export type AuthStatus = 'unknown' | 'authenticated' | 'anonymous'

interface AuthState {
  /** Access token: memory only, never written to any storage. */
  accessToken: string | null
  user: User | null
  /** unknown until the start-up refresh has answered. */
  status: AuthStatus
  setSession: (s: SessionReply) => void
  clear: () => void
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
  setSession: (s) => set({ accessToken: s.access_token, user: s.user, status: 'authenticated' }),
  clear: () => set({ accessToken: null, user: null, status: 'anonymous' }),
}))
