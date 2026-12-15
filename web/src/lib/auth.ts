import { useAuth, type SessionReply } from '../app/auth.store'
import { api } from './api'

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
