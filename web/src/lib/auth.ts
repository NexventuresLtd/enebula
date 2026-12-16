import { useAuth, type SessionReply, type User } from '../app/auth.store'
import { api } from './api'

/** The API's minimum password length (characters); a shorter one is refused in the form without a request. */
export const PASSWORD_MIN_CHARS = 8

export interface OtpRequestReply {
  sent: boolean
  expires_in: number
  /** Only when the API runs with OTP_DEV_ECHO in development. */
  dev_code?: string
}

/** POST /auth/otp/request. */
export function requestOtp(phone: string): Promise<OtpRequestReply> {
  return api.post<OtpRequestReply>('/auth/otp/request', { phone })
}

/** POST /auth/otp/verify; stores the session on success. */
export async function verifyOtp(phone: string, code: string): Promise<SessionReply> {
  const s = await api.post<SessionReply>('/auth/otp/verify', { phone, code })
  useAuth.getState().setSession(s)
  return s
}

/** POST /auth/login: phone + password; stores the session on success. The password goes in the body only. */
export async function passwordLogin(phone: string, password: string): Promise<SessionReply> {
  const s = await api.post<SessionReply>('/auth/login', { phone, password })
  useAuth.getState().setSession(s)
  return s
}

/** POST /auth/register: a new customer account (the phone stays unverified until a top-up from it); stores the session. */
export async function registerAccount(phone: string, password: string, fullName: string): Promise<SessionReply> {
  const s = await api.post<SessionReply>('/auth/register', { phone, password, ...(fullName ? { full_name: fullName } : {}) })
  useAuth.getState().setSession(s)
  return s
}

/**
 * POST /auth/password: sets (no `current`) or changes the password. The API ends every other
 * session and answers with a fresh one, which replaces this one.
 */
export async function changePassword(newPassword: string, current?: string): Promise<SessionReply> {
  const s = await api.post<SessionReply>('/auth/password', { ...(current ? { current_password: current } : {}), new_password: newPassword })
  useAuth.getState().setSession(s)
  return s
}

/** GET /auth/me: re-reads the signed-in user (for example after a top-up verified the phone). */
export async function reloadUser(): Promise<void> {
  const user = await api.get<User>('/auth/me')
  useAuth.getState().setUser(user)
}

/** POST /auth/staff/login; stores the session on success. */
export async function staffLogin(email: string, password: string): Promise<SessionReply> {
  const s = await api.post<SessionReply>('/auth/staff/login', { email, password })
  useAuth.getState().setSession(s)
  return s
}

/** Only same-app paths are followed after sign-in (no open redirects). */
export function safeNext(next: string | null): string | null {
  if (!next || !next.startsWith('/') || next.startsWith('//') || next.startsWith('/\\')) return null
  return next
}

/** POST /auth/email/request (sign-in) or /auth/password/forgot (reset): the answer never says whether the account exists. */
export function requestEmailCode(purpose: 'login' | 'reset', email: string, lang: string): Promise<OtpRequestReply> {
  return api.post<OtpRequestReply>(purpose === 'login' ? '/auth/email/request' : '/auth/password/forgot', { email, lang })
}

/** POST /auth/email/verify; stores the session on success. */
export async function emailLogin(email: string, code: string): Promise<SessionReply> {
  const s = await api.post<SessionReply>('/auth/email/verify', { email, code })
  useAuth.getState().setSession(s)
  return s
}

/** POST /auth/password/reset; every other session ends and a new one starts. */
export async function resetPassword(email: string, code: string, newPassword: string): Promise<SessionReply> {
  const s = await api.post<SessionReply>('/auth/password/reset', { email, code, new_password: newPassword })
  useAuth.getState().setSession(s)
  return s
}
