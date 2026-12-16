import { useQuery } from '@tanstack/react-query'
import { api } from './api'
import { minTopupRwf } from '../features/customer/topupConfig'

/** GET /config: public settings the screens follow instead of build-time guesses. */
export interface AppConfig {
  min_topup_rwf: number
  currency: string
  /** Which customer sign-in methods the API offers. */
  auth: { password: boolean; otp: boolean; email?: boolean; passkey?: boolean }
}

export const configKey = ['config'] as const

/**
 * What the app assumes when /config cannot be read (offline, 5xx): password sign-in only (the
 * API always has it), no SMS codes, and the build-time minimum top-up (VITE_MIN_TOPUP_RWF).
 */
export function fallbackConfig(): AppConfig {
  return { min_topup_rwf: minTopupRwf(), currency: 'RWF', auth: { password: true, otp: false } }
}

function sanitize(raw: Partial<AppConfig> | undefined): AppConfig {
  const base = fallbackConfig()
  if (!raw) return base
  const min = raw.min_topup_rwf
  return {
    min_topup_rwf: typeof min === 'number' && Number.isSafeInteger(min) && min > 0 ? min : base.min_topup_rwf,
    currency: typeof raw.currency === 'string' ? raw.currency : base.currency,
    auth: { password: raw.auth?.password ?? base.auth.password, otp: raw.auth?.otp === true, email: raw.auth?.email === true, passkey: raw.auth?.passkey === true },
  }
}

/** The config, read once per five minutes; `isSettled` says whether the answer (or the fallback) is final for now. */
export function useConfig() {
  const query = useQuery({
    queryKey: configKey,
    queryFn: async ({ signal }) => sanitize(await api.get<Partial<AppConfig>>('/config', { signal })),
    staleTime: 5 * 60_000,
    retry: false,
  })
  return { config: query.data ?? fallbackConfig(), isSettled: !query.isPending, isFallback: query.isError }
}

